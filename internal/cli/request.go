package cli

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"

	remotev1 "github.com/FireflyTang/codex-remote-client/protocol/gen/go/codex/remote/v1"
	"google.golang.org/protobuf/encoding/protojson"
)

type stringList []string

type optionalUint64 struct {
	value uint64
	set   bool
}

func (v *optionalUint64) String() string { return strconv.FormatUint(v.value, 10) }
func (v *optionalUint64) Set(raw string) error {
	parsed, err := strconv.ParseUint(raw, 10, 64)
	if err != nil {
		return err
	}
	v.value, v.set = parsed, true
	return nil
}

func (s *stringList) String() string { return strings.Join(*s, ",") }
func (s *stringList) Set(v string) error {
	*s = append(*s, v)
	return nil
}

func commandFlags(name string, stderr io.Writer) *flag.FlagSet {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.SetOutput(stderr)
	return fs
}

// BuildRequest converts one typed CLI subcommand into the corresponding
// protocol request body. Request metadata is added by the caller/client.
func BuildRequest(command string, args []string, stderr io.Writer) (*remotev1.Request, error) {
	switch command {
	case "get-host":
		fs := commandFlags(command, stderr)
		if err := fs.Parse(args); err != nil {
			return nil, err
		}
		if fs.NArg() != 0 {
			return nil, fmt.Errorf("%s takes no positional arguments", command)
		}
		return &remotev1.Request{Request: &remotev1.Request_GetHost{GetHost: &remotev1.GetHostRequest{}}}, nil
	case "list-directories":
		fs := commandFlags(command, stderr)
		parent := fs.String("parent", "", "parent directory")
		pageSize, pageToken := pageFlags(fs)
		if err := fs.Parse(args); err != nil {
			return nil, err
		}
		return &remotev1.Request{Request: &remotev1.Request_ListDirectories{ListDirectories: &remotev1.ListDirectoriesRequest{ParentPath: *parent, Page: page(*pageSize, *pageToken)}}}, noArgs(fs)
	case "list-session-candidates":
		fs := commandFlags(command, stderr)
		cwd := fs.String("cwd", "", "directory to inspect")
		pageSize, pageToken := pageFlags(fs)
		if err := fs.Parse(args); err != nil {
			return nil, err
		}
		if *cwd == "" {
			return nil, errors.New("--cwd is required")
		}
		return &remotev1.Request{Request: &remotev1.Request_ListSessionCandidates{ListSessionCandidates: &remotev1.ListSessionCandidatesRequest{Cwd: *cwd, Page: page(*pageSize, *pageToken)}}}, noArgs(fs)
	case "list-codexes":
		fs := commandFlags(command, stderr)
		pageSize, pageToken := pageFlags(fs)
		if err := fs.Parse(args); err != nil {
			return nil, err
		}
		return &remotev1.Request{Request: &remotev1.Request_ListCodexes{ListCodexes: &remotev1.ListCodexesRequest{Page: page(*pageSize, *pageToken)}}}, noArgs(fs)
	case "create-codex":
		fs := commandFlags(command, stderr)
		cwd := fs.String("cwd", "", "working directory")
		create := fs.Bool("create-directory", false, "create the directory if missing")
		title := fs.String("title", "", "display title")
		if err := fs.Parse(args); err != nil {
			return nil, err
		}
		if *cwd == "" {
			return nil, errors.New("--cwd is required")
		}
		return &remotev1.Request{Request: &remotev1.Request_CreateCodex{CreateCodex: &remotev1.CreateCodexRequest{Cwd: *cwd, CreateDirectoryIfMissing: *create, Title: *title}}}, noArgs(fs)
	case "import-session":
		fs := commandFlags(command, stderr)
		sessionID := fs.String("session-id", "", "native session ID")
		source := fs.String("source", "codex", "session source")
		if err := fs.Parse(args); err != nil {
			return nil, err
		}
		if *sessionID == "" {
			return nil, errors.New("--session-id is required")
		}
		return &remotev1.Request{Request: &remotev1.Request_ImportSession{ImportSession: &remotev1.ImportSessionRequest{SessionId: *sessionID, Source: *source}}}, noArgs(fs)
	case "watch":
		fs := commandFlags(command, stderr)
		codexID := fs.String("codex-id", "", "Codex ID")
		var afterSeq optionalUint64
		fs.Var(&afterSeq, "after-event-seq", "resume cursor event sequence")
		afterRun := fs.String("after-host-run-id", "", "resume cursor Host run ID")
		if err := fs.Parse(args); err != nil {
			return nil, err
		}
		if *codexID == "" {
			return nil, errors.New("--codex-id is required")
		}
		if afterSeq.set != (*afterRun != "") {
			return nil, errors.New("--after-event-seq and --after-host-run-id must be supplied together")
		}
		body := &remotev1.WatchCodexRequest{CodexId: *codexID, AfterHostRunId: *afterRun}
		if afterSeq.set {
			body.AfterEventSeq = &afterSeq.value
		}
		return &remotev1.Request{Request: &remotev1.Request_WatchCodex{WatchCodex: body}}, noArgs(fs)
	case "unwatch":
		fs := commandFlags(command, stderr)
		codexID := fs.String("codex-id", "", "Codex ID")
		if err := fs.Parse(args); err != nil {
			return nil, err
		}
		if *codexID == "" {
			return nil, errors.New("--codex-id is required")
		}
		return &remotev1.Request{Request: &remotev1.Request_UnwatchCodex{UnwatchCodex: &remotev1.UnwatchCodexRequest{CodexId: *codexID}}}, noArgs(fs)
	case "list-history":
		fs := commandFlags(command, stderr)
		codexID := fs.String("codex-id", "", "Codex ID")
		pageSize, pageToken := pageFlags(fs)
		if err := fs.Parse(args); err != nil {
			return nil, err
		}
		if *codexID == "" {
			return nil, errors.New("--codex-id is required")
		}
		return &remotev1.Request{Request: &remotev1.Request_ListHistory{ListHistory: &remotev1.ListHistoryRequest{CodexId: *codexID, Page: page(*pageSize, *pageToken)}}}, noArgs(fs)
	case "start-turn":
		fs := commandFlags(command, stderr)
		codexID := fs.String("codex-id", "", "Codex ID")
		var texts stringList
		fs.Var(&texts, "text", "input text (repeatable)")
		model := fs.String("model", "", "model")
		mode := fs.String("mode", "", "collaboration mode")
		approval := fs.String("approval-policy", "", "approval policy")
		effort := fs.String("reasoning-effort", "", "reasoning effort")
		if err := fs.Parse(args); err != nil {
			return nil, err
		}
		if *codexID == "" {
			return nil, errors.New("--codex-id is required")
		}
		if len(texts) == 0 {
			return nil, errors.New("at least one --text is required")
		}
		input := make([]*remotev1.UserInputPart, 0, len(texts))
		for _, text := range texts {
			input = append(input, &remotev1.UserInputPart{Content: &remotev1.UserInputPart_Text{Text: &remotev1.TextInput{Text: text}}})
		}
		return &remotev1.Request{Request: &remotev1.Request_StartTurn{StartTurn: &remotev1.StartTurnRequest{CodexId: *codexID, Input: input, Options: &remotev1.TurnOptions{Model: *model, Mode: *mode, ApprovalPolicy: *approval, ReasoningEffort: *effort}}}}, noArgs(fs)
	case "interrupt-turn":
		fs := commandFlags(command, stderr)
		codexID := fs.String("codex-id", "", "Codex ID")
		turnID := fs.String("turn-id", "", "turn ID")
		if err := fs.Parse(args); err != nil {
			return nil, err
		}
		if *codexID == "" || *turnID == "" {
			return nil, errors.New("--codex-id and --turn-id are required")
		}
		return &remotev1.Request{Request: &remotev1.Request_InterruptTurn{InterruptTurn: &remotev1.InterruptTurnRequest{CodexId: *codexID, TurnId: *turnID}}}, noArgs(fs)
	case "respond-approval":
		fs := commandFlags(command, stderr)
		codexID := fs.String("codex-id", "", "Codex ID")
		approvalID := fs.String("approval-id", "", "approval ID")
		decision := fs.String("decision", "", "allow, allow-for-session, or deny")
		if err := fs.Parse(args); err != nil {
			return nil, err
		}
		if *codexID == "" || *approvalID == "" {
			return nil, errors.New("--codex-id and --approval-id are required")
		}
		parsed, err := parseDecision(*decision)
		if err != nil {
			return nil, err
		}
		return &remotev1.Request{Request: &remotev1.Request_RespondApproval{RespondApproval: &remotev1.RespondApprovalRequest{CodexId: *codexID, ApprovalId: *approvalID, Decision: parsed}}}, noArgs(fs)
	case "respond-user-input":
		return buildUserInput(args, stderr)
	default:
		return nil, fmt.Errorf("unknown command %q", command)
	}
}

func pageFlags(fs *flag.FlagSet) (*uint, *string) {
	return fs.Uint("page-size", 0, "page size"), fs.String("page-token", "", "page token")
}
func page(size uint, token string) *remotev1.PageRequest {
	return &remotev1.PageRequest{PageSize: uint32(size), PageToken: token}
}
func noArgs(fs *flag.FlagSet) error {
	if fs.NArg() != 0 {
		return fmt.Errorf("unexpected positional arguments: %s", strings.Join(fs.Args(), " "))
	}
	return nil
}

func parseDecision(raw string) (remotev1.ApprovalDecision, error) {
	switch strings.ToLower(raw) {
	case "allow":
		return remotev1.ApprovalDecision_APPROVAL_DECISION_ALLOW, nil
	case "allow-for-session":
		return remotev1.ApprovalDecision_APPROVAL_DECISION_ALLOW_FOR_SESSION, nil
	case "deny":
		return remotev1.ApprovalDecision_APPROVAL_DECISION_DENY, nil
	default:
		return 0, errors.New("--decision must be allow, allow-for-session, or deny")
	}
}

func buildUserInput(args []string, stderr io.Writer) (*remotev1.Request, error) {
	fs := commandFlags("respond-user-input", stderr)
	codexID := fs.String("codex-id", "", "Codex ID")
	requestID := fs.String("request-id", "", "user-input request ID")
	answersFile := fs.String("answers-json", "", "JSON file containing an answer array")
	var selected, freeForm stringList
	fs.Var(&selected, "select", "question_id=option_id (repeatable)")
	fs.Var(&freeForm, "free-form", "question_id=text (repeatable)")
	if err := fs.Parse(args); err != nil {
		return nil, err
	}
	if *codexID == "" || *requestID == "" {
		return nil, errors.New("--codex-id and --request-id are required")
	}
	if err := noArgs(fs); err != nil {
		return nil, err
	}
	byQuestion := map[string]*remotev1.UserInputAnswer{}
	get := func(id string) *remotev1.UserInputAnswer {
		if byQuestion[id] == nil {
			byQuestion[id] = &remotev1.UserInputAnswer{QuestionId: id}
		}
		return byQuestion[id]
	}
	if *answersFile != "" {
		data, err := os.ReadFile(*answersFile)
		if err != nil {
			return nil, fmt.Errorf("read --answers-json: %w", err)
		}
		var raw []json.RawMessage
		if err := json.Unmarshal(data, &raw); err != nil {
			return nil, fmt.Errorf("parse --answers-json: %w", err)
		}
		for i, item := range raw {
			answer := &remotev1.UserInputAnswer{}
			if err := protojson.Unmarshal(item, answer); err != nil {
				return nil, fmt.Errorf("parse answer %d: %w", i+1, err)
			}
			if answer.QuestionId == "" {
				return nil, fmt.Errorf("answer %d has no questionId", i+1)
			}
			byQuestion[answer.QuestionId] = answer
		}
	}
	for _, raw := range selected {
		id, value, err := splitAnswer(raw)
		if err != nil {
			return nil, fmt.Errorf("--select: %w", err)
		}
		get(id).SelectedOptionIds = append(get(id).SelectedOptionIds, value)
	}
	for _, raw := range freeForm {
		id, value, err := splitAnswer(raw)
		if err != nil {
			return nil, fmt.Errorf("--free-form: %w", err)
		}
		get(id).FreeFormText = value
	}
	if len(byQuestion) == 0 {
		return nil, errors.New("provide --answers-json, --select, or --free-form")
	}
	answers := make([]*remotev1.UserInputAnswer, 0, len(byQuestion)) // deterministic order is useful in audit and tests.
	ids := make([]string, 0, len(byQuestion))
	for id := range byQuestion {
		ids = append(ids, id)
	}
	sortStrings(ids)
	for _, id := range ids {
		answers = append(answers, byQuestion[id])
	}
	return &remotev1.Request{Request: &remotev1.Request_RespondUserInput{RespondUserInput: &remotev1.RespondUserInputRequest{CodexId: *codexID, UserInputRequestId: *requestID, Answers: answers}}}, nil
}

func splitAnswer(raw string) (string, string, error) {
	id, value, ok := strings.Cut(raw, "=")
	if !ok || id == "" {
		return "", "", errors.New("expected question_id=value")
	}
	return id, value, nil
}
func sortStrings(v []string) {
	for i := 1; i < len(v); i++ {
		for j := i; j > 0 && v[j] < v[j-1]; j-- {
			v[j], v[j-1] = v[j-1], v[j]
		}
	}
}
