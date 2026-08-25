package cli

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"

	remotev1 "github.com/FireflyTang/codex-remote-protocol/gen/go/codex/remote/v1"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
)

func (r *Runner) Shell(ctx context.Context, input io.Reader, jsonMode bool) error {
	if jsonMode {
		return r.jsonShell(ctx, input)
	}
	return r.humanShell(ctx, input)
}

func (r *Runner) humanShell(ctx context.Context, input io.Reader) error {
	r.Client.SetForegroundCodexIDs(nil)
	defer r.Client.SetForegroundCodexIDs(nil)
	fmt.Fprintln(r.Stdout, "Codex Remote interactive shell. Type help for commands; quit exits.")
	if hello := r.Client.ServerHello(); hello != nil {
		fmt.Fprintf(r.Stdout, "Connected to Host %s (run %s).\n", hello.GetHostId(), hello.GetHostRunId())
	}
	var stateMu sync.RWMutex
	var currentCodex, activeTurn string
	eventCtx, stopEvents := context.WithCancel(ctx)
	defer stopEvents()
	go func() {
		for {
			select {
			case <-eventCtx.Done():
				return
			case change, ok := <-r.Changes:
				if !ok {
					r.Changes = nil
					continue
				}
				if change.Err != nil {
					fmt.Fprintf(r.Stderr, "\nConnection %s: %v\n", change.State, change.Err)
				} else {
					fmt.Fprintf(r.Stderr, "\nConnection %s.\n", change.State)
				}
			case event, ok := <-r.Client.Events():
				if !ok {
					fmt.Fprintln(r.Stderr, "\nEvent stream closed.")
					return
				}
				if event == nil {
					continue
				}
				renderEvent(r.Stdout, event)
				stateMu.Lock()
				if event.GetCodexId() == currentCodex {
					if turn := event.GetTurnUpdated(); turn != nil {
						if turn.GetStatus() == remotev1.TurnStatus_TURN_STATUS_RUNNING {
							activeTurn = turn.GetTurnId()
						} else if activeTurn == turn.GetTurnId() {
							activeTurn = ""
						}
					}
				}
				stateMu.Unlock()
			}
		}
	}()
	lines := scanLines(ctx, input, 4<<20)
	for {
		stateMu.RLock()
		selected, selectedTurn := currentCodex, activeTurn
		stateMu.RUnlock()
		if selected == "" {
			fmt.Fprint(r.Stdout, "codex> ")
		} else {
			fmt.Fprintf(r.Stdout, "codex[%s]> ", selected)
		}
		var scanned scanResult
		var ok bool
		select {
		case <-ctx.Done():
			return nil
		case scanned, ok = <-lines:
			if !ok {
				return nil
			}
			if scanned.err != nil {
				return scanned.err
			}
		}
		line := strings.TrimSpace(scanned.line)
		if line == "" {
			continue
		}
		command, rest, _ := strings.Cut(line, " ")
		command = strings.ToLower(command)
		rest = strings.TrimSpace(rest)
		if command == "quit" || command == "exit" {
			return nil
		}
		if command == "help" {
			shellHelp(r.Stdout)
			continue
		}
		if command == "clear" || command == "use" {
			if command == "clear" || rest == "clear" {
				stateMu.Lock()
				currentCodex, activeTurn = "", ""
				stateMu.Unlock()
				r.Client.SetForegroundCodexIDs(nil)
				fmt.Fprintln(r.Stdout, "Current Codex cleared.")
				continue
			}
			if rest == "" {
				fmt.Fprintln(r.Stderr, "use requires a Codex ID")
				continue
			}
			if err := r.ensureWatch(ctx, rest); err != nil {
				fmt.Fprintf(r.Stderr, "watch %s: %v\n", rest, err)
				continue
			}
			stateMu.Lock()
			currentCodex = rest
			stateMu.Unlock()
			r.Client.SetForegroundCodexIDs([]string{rest})
			fmt.Fprintf(r.Stdout, "Current Codex: %s (watch active)\n", rest)
			continue
		}
		if command == "reconnect" {
			if err := r.Client.Reconnect(ctx); err != nil {
				fmt.Fprintf(r.Stderr, "reconnect: %v\n", err)
			} else {
				fmt.Fprintln(r.Stdout, "Reconnected; successful watches were restored.")
			}
			continue
		}
		if command == "ask" && selected != "" {
			if err := r.ensureWatch(ctx, selected); err != nil {
				fmt.Fprintf(r.Stderr, "watch %s: %v\n", selected, err)
				continue
			}
		}
		request, err := r.humanRequest(command, rest, selected, selectedTurn)
		if err != nil {
			fmt.Fprintf(r.Stderr, "%v\n", err)
			continue
		}
		response, err := r.Call(ctx, request)
		if err != nil {
			fmt.Fprintf(r.Stderr, "%v\n", err)
			continue
		}
		renderResponse(r.Stdout, response)
		stateMu.Lock()
		selectedAfter := currentCodex
		if created := response.GetCreateCodex(); created != nil && created.GetCodex() != nil {
			currentCodex = created.GetCodex().GetCodexId()
			selectedAfter = currentCodex
		}
		if imported := response.GetImportSession(); imported != nil && imported.GetCodex() != nil {
			currentCodex = imported.GetCodex().GetCodexId()
			selectedAfter = currentCodex
		}
		if unmanaged := response.GetUnmanageCodex(); unmanaged != nil && unmanaged.GetCodex().GetCodexId() == currentCodex {
			currentCodex, activeTurn, selectedAfter = "", "", ""
		}
		if forgotten := response.GetForgetCodex(); forgotten != nil && forgotten.GetCodexId() == currentCodex {
			currentCodex, activeTurn, selectedAfter = "", "", ""
		}
		if started := response.GetStartTurn(); started != nil {
			activeTurn = started.GetTurnId()
		}
		stateMu.Unlock()
		r.Client.SetForegroundCodexIDs(foregroundID(selectedAfter))
		if created := response.GetCreateCodex(); created != nil && created.GetCodex() != nil {
			if err := r.ensureWatch(ctx, created.GetCodex().GetCodexId()); err != nil {
				fmt.Fprintf(r.Stderr, "automatic watch: %v\n", err)
			}
		}
		if imported := response.GetImportSession(); imported != nil && imported.GetCodex() != nil {
			if err := r.ensureWatch(ctx, imported.GetCodex().GetCodexId()); err != nil {
				fmt.Fprintf(r.Stderr, "automatic watch: %v\n", err)
			}
		}
	}
}

func (r *Runner) humanRequest(command, rest, currentCodex, activeTurn string) (*remotev1.Request, error) {
	switch command {
	case "status", "doctor":
		return BuildRequest("get-host", nil, r.Stderr)
	case "dirs":
		return BuildRequest("list-directories", []string{"--parent", rest}, r.Stderr)
	case "sessions":
		if rest == "" {
			return nil, errors.New("sessions requires a directory")
		}
		return BuildRequest("list-session-candidates", []string{"--cwd", rest}, r.Stderr)
	case "codexes":
		return BuildRequest("list-codexes", nil, r.Stderr)
	case "create":
		fields := strings.Fields(rest)
		if len(fields) == 0 {
			return nil, errors.New("create requires a directory")
		}
		args := []string{"--cwd", fields[0]}
		if len(fields) > 1 {
			args = append(args, "--title", strings.Join(fields[1:], " "))
		}
		return BuildRequest("create-codex", args, r.Stderr)
	case "import":
		fields := strings.Fields(rest)
		if len(fields) == 0 {
			return nil, errors.New("import requires a session ID")
		}
		args := []string{"--session-id", fields[0]}
		if len(fields) > 1 {
			args = append(args, "--source", fields[1])
		}
		return BuildRequest("import-session", args, r.Stderr)
	case "watch":
		id := rest
		if id == "" {
			id = currentCodex
		}
		if id == "" {
			return nil, errors.New("watch requires a Codex ID or current `use` context")
		}
		return BuildRequest("watch", []string{"--codex-id", id}, r.Stderr)
	case "history":
		id := rest
		if id == "" {
			id = currentCodex
		}
		if id == "" {
			return nil, errors.New("history requires a Codex ID or current `use` context")
		}
		return BuildRequest("list-history", []string{"--codex-id", id}, r.Stderr)
	case "unmanage":
		id := rest
		if id == "" {
			id = currentCodex
		}
		if id == "" {
			return nil, errors.New("unmanage requires a Codex ID or current `use` context")
		}
		return BuildRequest("unmanage-codex", []string{"--codex-id", id}, r.Stderr)
	case "rename":
		fields := strings.Fields(rest)
		if len(fields) < 2 {
			return nil, errors.New("rename requires a Codex ID and title")
		}
		return BuildRequest("rename-codex", []string{"--codex-id", fields[0], "--title", strings.Join(fields[1:], " ")}, r.Stderr)
	case "forget":
		id := rest
		if id == "" {
			id = currentCodex
		}
		if id == "" {
			return nil, errors.New("forget requires a Codex ID or current `use` context")
		}
		return BuildRequest("forget-codex", []string{"--codex-id", id}, r.Stderr)
	case "ask":
		if currentCodex == "" {
			return nil, errors.New("select a Codex with `use` before ask")
		}
		if rest == "" {
			return nil, errors.New("ask requires text")
		}
		return BuildRequest("start-turn", []string{"--codex-id", currentCodex, "--text", rest}, r.Stderr)
	case "interrupt":
		turn := rest
		if turn == "" {
			turn = activeTurn
		}
		if currentCodex == "" || turn == "" {
			return nil, errors.New("interrupt needs a current Codex and turn ID")
		}
		return BuildRequest("interrupt-turn", []string{"--codex-id", currentCodex, "--turn-id", turn}, r.Stderr)
	case "approve":
		return r.humanApproval(currentCodex, rest)
	case "answer":
		return r.humanAnswer(currentCodex, rest)
	default:
		return nil, fmt.Errorf("unknown shell command %q; type help", command)
	}
}

func foregroundID(id string) []string {
	if id == "" {
		return nil
	}
	return []string{id}
}

func (r *Runner) humanApproval(currentCodex, raw string) (*remotev1.Request, error) {
	fields := strings.Fields(raw)
	codexID := currentCodex
	if len(fields) == 3 {
		codexID, fields = fields[0], fields[1:]
	}
	if codexID == "" || len(fields) != 2 {
		return nil, errors.New("usage: approve [CODEX_ID] APPROVAL_ID allow|allow-for-session|deny")
	}
	decision, err := parseDecision(fields[1])
	if err != nil {
		return nil, err
	}
	view, ok := r.Client.CurrentView(codexID)
	if !ok {
		return nil, fmt.Errorf("Codex %q is not watched; run `use %s` first", codexID, codexID)
	}
	var pending *remotev1.Approval
	for _, item := range view.GetPendingRequests() {
		if candidate := item.GetApproval(); candidate != nil && candidate.GetApprovalId() == fields[0] {
			pending = candidate
			break
		}
	}
	if pending == nil {
		return nil, fmt.Errorf("pending approval %q is not in Codex %q CurrentView", fields[0], codexID)
	}
	if pending.GetStatus() != remotev1.ApprovalStatus_APPROVAL_STATUS_PENDING {
		return nil, fmt.Errorf("approval %q is already %s", fields[0], shortEnum(pending.GetStatus().String()))
	}
	allowed := false
	for _, candidate := range pending.GetAllowedDecisions() {
		if candidate == decision {
			allowed = true
			break
		}
	}
	if !allowed {
		choices := make([]string, 0, len(pending.GetAllowedDecisions()))
		for _, candidate := range pending.GetAllowedDecisions() {
			choices = append(choices, shortEnum(candidate.String()))
		}
		return nil, fmt.Errorf("decision %q is not allowed for approval %q; choose %s", fields[1], fields[0], strings.Join(choices, ", "))
	}
	return BuildRequest("respond-approval", []string{"--codex-id", codexID, "--approval-id", fields[0], "--decision", fields[1]}, r.Stderr)
}

func (r *Runner) ensureWatch(ctx context.Context, codexID string) error {
	if r.Client.IsWatching(codexID) {
		return nil
	}
	request, err := BuildRequest("watch", []string{"--codex-id", codexID}, r.Stderr)
	if err != nil {
		return err
	}
	response, err := r.Call(ctx, request)
	if err != nil {
		return err
	}
	renderResponse(r.Stdout, response)
	return nil
}

func (r *Runner) humanAnswer(codexID, raw string) (*remotev1.Request, error) {
	fields := strings.Fields(raw)
	if len(fields) >= 3 && !strings.Contains(fields[1], "=") {
		codexID, fields = fields[0], fields[1:]
	}
	if codexID == "" || len(fields) < 2 {
		return nil, errors.New("usage: answer [CODEX_ID] REQUEST_ID Q=OPTION[,OPTION] or Q:=FREE_TEXT")
	}
	requestID := fields[0]
	view, ok := r.Client.CurrentView(codexID)
	if !ok {
		return nil, errors.New("current Codex is not watched; run `watch` first")
	}
	var pending *remotev1.UserInputRequestState
	for _, item := range view.GetPendingRequests() {
		if candidate := item.GetUserInput(); candidate != nil && candidate.GetUserInputRequestId() == requestID {
			pending = candidate
			break
		}
	}
	if pending == nil {
		return nil, fmt.Errorf("pending user-input request %q is not in CurrentView", requestID)
	}
	if pending.GetResolved() {
		return nil, fmt.Errorf("user-input request %q is already resolved", requestID)
	}
	questions := map[string]*remotev1.UserInputQuestion{}
	for _, question := range pending.GetQuestions() {
		questions[question.GetQuestionId()] = question
	}
	args := []string{"--codex-id", codexID, "--request-id", requestID}
	for _, spec := range fields[1:] {
		if id, value, found := strings.Cut(spec, ":="); found {
			question := questions[id]
			if question == nil {
				return nil, fmt.Errorf("unknown question %q", id)
			}
			if !question.GetAllowsFreeForm() {
				return nil, fmt.Errorf("question %q does not allow free-form input", id)
			}
			args = append(args, "--free-form", id+"="+value)
			continue
		}
		id, values, found := strings.Cut(spec, "=")
		if !found || id == "" || values == "" {
			return nil, fmt.Errorf("invalid answer %q; use Q=OPTION[,OPTION] or Q:=TEXT", spec)
		}
		question := questions[id]
		if question == nil {
			return nil, fmt.Errorf("unknown question %q", id)
		}
		selected := strings.Split(values, ",")
		if len(selected) > 1 && !question.GetAllowsMultiple() {
			return nil, fmt.Errorf("question %q does not allow multiple selections", id)
		}
		allowed := map[string]bool{}
		for _, option := range question.GetOptions() {
			allowed[option.GetOptionId()] = true
		}
		for _, option := range selected {
			if !allowed[option] {
				return nil, fmt.Errorf("unknown option %q for question %q", option, id)
			}
			args = append(args, "--select", id+"="+option)
		}
	}
	return BuildRequest("respond-user-input", args, r.Stderr)
}

func shellHelp(w io.Writer) {
	fmt.Fprintln(w, `Shell commands:
  status | doctor              Host/runtime status
  dirs [parent]                List directories
  sessions DIR                 Find native sessions
  codexes                      List managed Codexes
  create DIR [title]           Create and select a Codex
  import SESSION_ID [source]   Import and select a session
  use CODEX_ID|clear           Select the current Codex, or clear selection
  clear                        Clear the current Codex selection
  watch [CODEX_ID]             Watch current/specified Codex
  ask TEXT                     Start a turn and stream its events
  history [CODEX_ID]           Show history
  unmanage [CODEX_ID]          Release the management lease
  rename CODEX_ID TITLE         Change a Codex display title
  forget [CODEX_ID]             Delete an unmanaged Codex Host record
  interrupt [TURN_ID]          Interrupt current/latest turn
  approve [CODEX] ID DECISION  Resolve an allowed pending approval
  answer [CODEX] ID Q=OPT,...   Select option IDs (supports multi-select)
  answer [CODEX] ID Q:=TEXT     Supply an explicit free-form answer
  reconnect                    Reconnect and restore watches
  help                         Show this help
  quit                         Exit`)
}

type shellInput struct {
	Op        string          `json:"op"`
	RequestID string          `json:"requestId,omitempty"`
	Type      string          `json:"type,omitempty"`
	Payload   json.RawMessage `json:"payload,omitempty"`
	CodexID   string          `json:"codexId,omitempty"`
}

func (r *Runner) jsonShell(ctx context.Context, input io.Reader) error {
	var writeMu sync.Mutex
	writeJSON := func(value any) {
		writeMu.Lock()
		defer writeMu.Unlock()
		data, err := json.Marshal(value)
		if err != nil {
			fmt.Fprintf(r.Stderr, "encode shell output: %v\n", err)
			return
		}
		fmt.Fprintf(r.Stdout, "%s\n", data)
	}
	workerCtx, cancelWorkers := context.WithCancel(ctx)
	var workers sync.WaitGroup
	defer func() { cancelWorkers(); workers.Wait() }()
	workers.Add(1)
	go func() {
		defer workers.Done()
		for {
			select {
			case <-workerCtx.Done():
				return
			case change, ok := <-r.Changes:
				if !ok {
					r.Changes = nil
					continue
				}
				out := map[string]any{"kind": "connection", "state": change.State}
				if change.Err != nil {
					out["error"] = change.Err.Error()
				}
				if change.ServerHello != nil {
					data, _ := jsonMarshal.Marshal(change.ServerHello)
					out["serverHello"] = json.RawMessage(data)
				}
				writeJSON(out)
			case event, ok := <-r.Client.Events():
				if !ok {
					writeJSON(map[string]any{"kind": "connection", "state": "closed"})
					return
				}
				if event != nil {
					data, _ := jsonMarshal.Marshal(event)
					writeJSON(map[string]any{"kind": "event", "event": json.RawMessage(data)})
				}
			}
		}
	}()
	lines := scanLines(workerCtx, input, 8<<20)
	for {
		var scanned scanResult
		var ok bool
		select {
		case <-workerCtx.Done():
			return nil
		case scanned, ok = <-lines:
			if !ok {
				return nil
			}
			if scanned.err != nil {
				return scanned.err
			}
		}
		var in shellInput
		if err := json.Unmarshal([]byte(scanned.line), &in); err != nil {
			writeJSON(map[string]any{"kind": "error", "error": err.Error()})
			continue
		}
		switch in.Op {
		case "close":
			return nil
		case "state":
			view, ok := r.Client.CurrentView(in.CodexID)
			if !ok {
				writeJSON(map[string]any{"kind": "state", "codexId": in.CodexID, "found": false})
			} else {
				data, _ := jsonMarshal.Marshal(view)
				writeJSON(map[string]any{"kind": "state", "codexId": in.CodexID, "found": true, "currentView": json.RawMessage(data)})
			}
		case "reconnect":
			if err := r.Client.Reconnect(workerCtx); err != nil {
				writeJSON(map[string]any{"kind": "error", "op": "reconnect", "error": err.Error()})
			}
		case "rpc":
			request, err := requestFromShell(in)
			if err != nil {
				writeJSON(map[string]any{"kind": "error", "requestId": in.RequestID, "error": err.Error()})
				continue
			}
			workers.Add(1)
			go func() {
				defer workers.Done()
				clearForeground := r.setRequestForeground(request)
				defer clearForeground()
				response, err := r.Call(workerCtx, request)
				if err != nil {
					writeJSON(map[string]any{"kind": "error", "requestId": request.GetRequestId(), "error": err.Error()})
					return
				}
				data, _ := jsonMarshal.Marshal(response)
				writeJSON(map[string]any{"kind": "response", "requestId": response.GetRequestId(), "response": json.RawMessage(data)})
			}()
		default:
			writeJSON(map[string]any{"kind": "error", "error": "op must be rpc, state, reconnect, or close"})
		}
	}
}

type scanResult struct {
	line string
	err  error
}

// scanLines isolates Scanner.Scan because an arbitrary io.Reader has no
// cancellation contract. The shell never waits for this goroutine: if the
// reader remains blocked after ctx cancellation, process shutdown proceeds and
// the goroutine is allowed to end with the process. Buffered delivery plus the
// ctx-select prevents it from becoming stuck trying to send after the shell
// has returned.
func scanLines(ctx context.Context, input io.Reader, maxTokenBytes int) <-chan scanResult {
	results := make(chan scanResult, 1)
	go func() {
		defer close(results)
		scanner := bufio.NewScanner(input)
		scanner.Buffer(make([]byte, 4096), maxTokenBytes)
		for scanner.Scan() {
			select {
			case results <- scanResult{line: scanner.Text()}:
			case <-ctx.Done():
				return
			}
		}
		if err := scanner.Err(); err != nil {
			select {
			case results <- scanResult{err: err}:
			case <-ctx.Done():
			}
		}
	}()
	return results
}

func requestFromShell(in shellInput) (*remotev1.Request, error) {
	request := &remotev1.Request{RequestId: in.RequestID}
	if request.RequestId == "" {
		request.RequestId = newID()
	}
	var target proto.Message
	switch in.Type {
	case "getHost":
		body := &remotev1.GetHostRequest{}
		request.Request = &remotev1.Request_GetHost{GetHost: body}
		target = body
	case "listDirectories":
		body := &remotev1.ListDirectoriesRequest{}
		request.Request = &remotev1.Request_ListDirectories{ListDirectories: body}
		target = body
	case "listSessionCandidates":
		body := &remotev1.ListSessionCandidatesRequest{}
		request.Request = &remotev1.Request_ListSessionCandidates{ListSessionCandidates: body}
		target = body
	case "listCodexes":
		body := &remotev1.ListCodexesRequest{}
		request.Request = &remotev1.Request_ListCodexes{ListCodexes: body}
		target = body
	case "createCodex":
		body := &remotev1.CreateCodexRequest{}
		request.Request = &remotev1.Request_CreateCodex{CreateCodex: body}
		target = body
	case "importSession":
		body := &remotev1.ImportSessionRequest{}
		request.Request = &remotev1.Request_ImportSession{ImportSession: body}
		target = body
	case "watchCodex":
		body := &remotev1.WatchCodexRequest{}
		request.Request = &remotev1.Request_WatchCodex{WatchCodex: body}
		target = body
	case "unwatchCodex":
		body := &remotev1.UnwatchCodexRequest{}
		request.Request = &remotev1.Request_UnwatchCodex{UnwatchCodex: body}
		target = body
	case "listHistory":
		body := &remotev1.ListHistoryRequest{}
		request.Request = &remotev1.Request_ListHistory{ListHistory: body}
		target = body
	case "startTurn":
		body := &remotev1.StartTurnRequest{}
		request.Request = &remotev1.Request_StartTurn{StartTurn: body}
		target = body
	case "interruptTurn":
		body := &remotev1.InterruptTurnRequest{}
		request.Request = &remotev1.Request_InterruptTurn{InterruptTurn: body}
		target = body
	case "respondApproval":
		body := &remotev1.RespondApprovalRequest{}
		request.Request = &remotev1.Request_RespondApproval{RespondApproval: body}
		target = body
	case "respondUserInput":
		body := &remotev1.RespondUserInputRequest{}
		request.Request = &remotev1.Request_RespondUserInput{RespondUserInput: body}
		target = body
	case "unmanageCodex":
		body := &remotev1.UnmanageCodexRequest{}
		request.Request = &remotev1.Request_UnmanageCodex{UnmanageCodex: body}
		target = body
	case "renameCodex":
		body := &remotev1.RenameCodexRequest{}
		request.Request = &remotev1.Request_RenameCodex{RenameCodex: body}
		target = body
	case "forgetCodex":
		body := &remotev1.ForgetCodexRequest{}
		request.Request = &remotev1.Request_ForgetCodex{ForgetCodex: body}
		target = body
	case "getWorkspace":
		body := &remotev1.GetWorkspaceRequest{}
		request.Request = &remotev1.Request_GetWorkspace{GetWorkspace: body}
		target = body
	case "listWorkspaceEntries":
		body := &remotev1.ListWorkspaceEntriesRequest{}
		request.Request = &remotev1.Request_ListWorkspaceEntries{ListWorkspaceEntries: body}
		target = body
	case "readWorkspaceTextFile":
		body := &remotev1.ReadWorkspaceTextFileRequest{}
		request.Request = &remotev1.Request_ReadWorkspaceTextFile{ReadWorkspaceTextFile: body}
		target = body
	case "writeWorkspaceTextFile":
		body := &remotev1.WriteWorkspaceTextFileRequest{}
		request.Request = &remotev1.Request_WriteWorkspaceTextFile{WriteWorkspaceTextFile: body}
		target = body
	case "uploadWorkspaceEntry":
		body := &remotev1.UploadWorkspaceEntryRequest{}
		request.Request = &remotev1.Request_UploadWorkspaceEntry{UploadWorkspaceEntry: body}
		target = body
	case "downloadWorkspaceEntry":
		body := &remotev1.DownloadWorkspaceEntryRequest{}
		request.Request = &remotev1.Request_DownloadWorkspaceEntry{DownloadWorkspaceEntry: body}
		target = body
	default:
		return nil, fmt.Errorf("unknown RPC type %q", in.Type)
	}
	if len(in.Payload) == 0 {
		in.Payload = []byte("{}")
	}
	if target == nil {
		return nil, errors.New("internal shell protobuf type error")
	}
	if err := protojson.Unmarshal(in.Payload, target); err != nil {
		return nil, fmt.Errorf("decode payload: %w", err)
	}
	return request, nil
}
