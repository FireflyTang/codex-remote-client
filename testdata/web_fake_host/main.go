// web_fake_host is an independent browser black-box fixture. It speaks only
// the public WebSocket + ProtoJSON contract and intentionally imports no
// codex-remote client packages.
package main

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/coder/websocket"
)

const subprotocol = "codex-remote.v1.protojson"

type peer struct {
	conn *websocket.Conn
	mu   sync.Mutex
}

func (p *peer) send(value any) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	raw, err := json.Marshal(value)
	if err != nil {
		return err
	}
	return p.conn.Write(ctx, websocket.MessageText, raw)
}

type fixture struct {
	mu               sync.Mutex
	hostRun          int
	connection       int
	peers            map[int]*peer
	codexes          map[string]map[string]any
	heads            map[string]uint64
	events           map[string][]map[string]any
	watches          map[int]map[string]bool
	requests         []map[string]any
	watchLog         []map[string]any
	clientHello      []map[string]any
	pongs            int
	foregroundPongs  [][]string
	forgottenWatches []map[string]any
	nextError        string
	historyErrors    map[string]string
	materialized     map[string]bool
	firstPrompts     map[string]string
	historyHandoff   map[string]historyHandoff
	historyReplies   map[string]int
	terminalTurns    map[string]map[string]any
	workspaces       map[string]*workspaceFixture
}

// workspaceFixture deliberately models the protocol concurrency boundary: reads
// are available while an agent runs, but every mutation must carry the current
// quiescence token and revision.
type workspaceFixture struct {
	access  map[string]any
	entries map[string]map[string]any
	text    map[string]string
	bytes   map[string][]byte
}

type historyHandoff struct {
	delay  time.Duration
	result string
}

func main() {
	listen := flag.String("listen", "127.0.0.1:0", "loopback address")
	webRoot := flag.String("web-root", "", "built web directory to serve")
	flag.Parse()
	ln, err := net.Listen("tcp", *listen)
	if err != nil {
		log.Fatal(err)
	}
	f := newFixture()
	mux := http.NewServeMux()
	mux.HandleFunc("/connect", f.connect)
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("ok\n")) })
	mux.HandleFunc("/admin/state", f.adminState)
	mux.HandleFunc("/admin/disconnect", f.adminDisconnect)
	mux.HandleFunc("/admin/restart", f.adminRestart)
	mux.HandleFunc("/admin/malformed", f.adminMalformed)
	mux.HandleFunc("/admin/fail-next", f.adminFailNext)
	mux.HandleFunc("/admin/emit-offline", f.adminEmitOffline)
	mux.HandleFunc("/admin/history-error", f.adminHistoryError)
	mux.HandleFunc("/admin/history-handoff", f.adminHistoryHandoff)
	mux.HandleFunc("/admin/emit-warning-noise", f.adminEmitWarningNoise)
	mux.HandleFunc("/admin/management", f.adminManagement)
	mux.HandleFunc("/admin/workspace-access", f.adminWorkspaceAccess)
	mux.HandleFunc("/admin/ping", f.adminPing)
	mux.HandleFunc("/favicon.ico", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) })
	if *webRoot != "" {
		root, err := filepath.Abs(*webRoot)
		if err != nil {
			log.Fatal(err)
		}
		mux.Handle("/", http.FileServer(http.Dir(root)))
	}
	base := "http://" + ln.Addr().String()
	fmt.Printf("PAGE_URL=%s\nWS_URL=ws://%s/connect\n", base, ln.Addr().String())
	if err := (&http.Server{Handler: mux}).Serve(ln); err != nil && err != http.ErrServerClosed {
		log.Fatal(err)
	}
}

func newFixture() *fixture {
	return &fixture{
		hostRun: 1, peers: map[int]*peer{}, watches: map[int]map[string]bool{}, heads: map[string]uint64{"codex-alpha": 0, "codex-beta": 0}, events: map[string][]map[string]any{}, historyErrors: map[string]string{}, materialized: map[string]bool{"codex-alpha": true, "codex-beta": true}, firstPrompts: map[string]string{}, historyHandoff: map[string]historyHandoff{}, historyReplies: map[string]int{}, terminalTurns: map[string]map[string]any{},
		codexes: map[string]map[string]any{
			"codex-alpha": managedCodex("codex-alpha", "Alpha workspace", "/work/alpha", "CODEX_STATUS_IDLE", "MANAGEMENT_STATE_MANAGED", ms()),
			"codex-beta":  managedCodex("codex-beta", "Beta approvals", "/work/beta", "CODEX_STATUS_WAITING_FOR_APPROVAL", "MANAGEMENT_STATE_EXPIRING_SOON", msOffset(-1000)),
		},
		workspaces: map[string]*workspaceFixture{
			"codex-alpha": newWorkspaceFixture("ALLOWED", 1),
			"codex-beta":  newWorkspaceFixture("BUSY", 4),
		},
	}
}

func (f *fixture) connect(w http.ResponseWriter, r *http.Request) {
	if !containsToken(r.Header.Values("Sec-WebSocket-Protocol"), subprotocol) {
		http.Error(w, "required WebSocket subprotocol: "+subprotocol, http.StatusUpgradeRequired)
		return
	}
	c, err := websocket.Accept(w, r, &websocket.AcceptOptions{InsecureSkipVerify: true, Subprotocols: []string{subprotocol}})
	if err != nil {
		return
	}
	if c.Subprotocol() != subprotocol {
		_ = c.Close(websocket.StatusPolicyViolation, "required subprotocol")
		return
	}
	p := &peer{conn: c}
	f.mu.Lock()
	f.connection++
	connectionID := f.connection
	f.peers[connectionID] = p
	f.watches[connectionID] = map[string]bool{}
	run := f.hostRun
	f.mu.Unlock()
	defer func() {
		f.mu.Lock()
		delete(f.peers, connectionID)
		delete(f.watches, connectionID)
		f.mu.Unlock()
		c.CloseNow()
	}()

	typ, raw, err := c.Read(r.Context())
	if err != nil || typ != websocket.MessageText {
		return
	}
	var first map[string]any
	if json.Unmarshal(raw, &first) != nil || first["clientHello"] == nil {
		return
	}
	hello, _ := first["clientHello"].(map[string]any)
	if uint64Value(mapValue(hello, "protocolVersion", "minor")) != 1 || uint64Value(mapValue(hello, "protocolVersion", "major")) != 1 || uint64Value(mapValue(hello, "protocolVersion", "patch")) != 2 {
		_ = p.send(map[string]any{"close": map[string]any{"code": "CLOSE_CODE_PROTOCOL_VERSION_UNSUPPORTED", "message": "Host protocol must be exactly 1.1.2", "reconnectAllowed": false}})
		_ = c.Close(websocket.StatusPolicyViolation, "Host protocol must be exactly 1.1.2")
		return
	}
	f.mu.Lock()
	f.clientHello = append(f.clientHello, cloneMap(hello))
	f.mu.Unlock()
	if err := p.send(serverHello(connectionID, run)); err != nil {
		return
	}
	_ = p.send(map[string]any{"ping": map[string]any{"nonce": "41", "sentAtUnixMs": ms()}})

	for {
		typ, raw, err = c.Read(context.Background())
		if err != nil {
			return
		}
		if typ != websocket.MessageText {
			return
		}
		var frame map[string]json.RawMessage
		if json.Unmarshal(raw, &frame) != nil {
			return
		}
		if frame["pong"] != nil {
			var pong map[string]any
			_ = json.Unmarshal(frame["pong"], &pong)
			updates := []struct {
				id    string
				codex map[string]any
			}{}
			f.mu.Lock()
			f.pongs++
			foreground := []string{}
			for _, rawID := range sliceValue(pong["foregroundCodexIds"]) {
				id, _ := rawID.(string)
				if id != "" {
					foreground = append(foreground, id)
				}
				if c := f.codexes[id]; c != nil && c["managementState"] != "MANAGEMENT_STATE_UNMANAGED" {
					before := fmt.Sprint(c["managedUntilUnixMs"])
					c["managementState"] = "MANAGEMENT_STATE_MANAGED"
					c["managedUntilUnixMs"] = msOffset(120 * 60 * 1000)
					if before != c["managedUntilUnixMs"] || c["managementState"] != "MANAGEMENT_STATE_MANAGED" {
						updates = append(updates, struct {
							id    string
							codex map[string]any
						}{id, cloneMap(c)})
					}
				}
			}
			f.foregroundPongs = append(f.foregroundPongs, foreground)
			f.mu.Unlock()
			for _, update := range updates {
				f.broadcast(update.id, map[string]any{"codexUpdated": map[string]any{"codex": update.codex}}, nil)
			}
			continue
		}
		if frame["request"] != nil {
			go f.handleRequest(connectionID, p, frame["request"])
		}
	}
}

func (f *fixture) handleRequest(connectionID int, p *peer, raw json.RawMessage) {
	var req map[string]json.RawMessage
	if json.Unmarshal(raw, &req) != nil {
		return
	}
	var requestID string
	_ = json.Unmarshal(req["requestId"], &requestID)
	operation := requestType(req)
	var payload map[string]any
	_ = json.Unmarshal(req[operation], &payload)
	f.mu.Lock()
	f.requests = append(f.requests, map[string]any{"operation": operation, "payload": payload, "requestId": requestID})
	fail := f.nextError == operation
	if fail {
		f.nextError = ""
	}
	f.mu.Unlock()
	if fail {
		_ = p.send(response(requestID, "error", map[string]any{"code": "ERROR_CODE_INVALID_REQUEST", "message": "fixture rejected " + operation}))
		return
	}

	result := map[string]any{}
	historyCodexID := ""
	switch operation {
	case "getHost":
		result = map[string]any{"host": hostInfo(), "capabilities": capabilities()}
	case "listCodexes":
		f.mu.Lock()
		ids := make([]string, 0, len(f.codexes))
		for id := range f.codexes {
			ids = append(ids, id)
		}
		sort.Strings(ids)
		items := make([]any, 0, len(ids))
		for _, id := range ids {
			items = append(items, cloneMap(f.codexes[id]))
		}
		f.mu.Unlock()
		result = map[string]any{"codexes": items, "page": map[string]any{}}
	case "listDirectories":
		parent := text(payload["parentPath"], "/")
		directories, code, message := directoryListing(parent)
		if code != "" {
			_ = p.send(response(requestID, "error", map[string]any{"code": code, "message": message, "metadata": map[string]any{"path": parent}}))
			return
		}
		result = map[string]any{"parentPath": parent, "directories": directories, "page": map[string]any{}}
	case "listSessionCandidates":
		cwd := text(payload["cwd"], "")
		if cwd == "/home/test/123" {
			_ = p.send(response(requestID, "error", map[string]any{"code": "ERROR_CODE_DIRECTORY_NOT_FOUND", "message": "directory does not exist: /home/test/123", "metadata": map[string]any{"path": cwd}}))
			return
		}
		if cwd == "/work/forbidden" {
			_ = p.send(response(requestID, "error", map[string]any{"code": "ERROR_CODE_DIRECTORY_NOT_ACCESSIBLE", "message": "directory is not accessible: /work/forbidden", "metadata": map[string]any{"path": cwd}}))
			return
		}
		result = map[string]any{"normalizedCwd": cwd, "sessions": sessionCandidates(cwd), "page": map[string]any{}}
	case "createCodex":
		created := managedCodex("codex-created", text(payload["title"], "Created from browser"), text(payload["cwd"], "/work/new-project"), "CODEX_STATUS_IDLE", "MANAGEMENT_STATE_MANAGED", ms())
		f.mu.Lock()
		f.codexes["codex-created"] = created
		f.heads["codex-created"] = 0
		f.materialized["codex-created"] = false
		f.workspaces["codex-created"] = newWorkspaceFixture("ALLOWED", 1)
		f.mu.Unlock()
		result = map[string]any{"codex": cloneMap(created), "directoryCreated": true, "deduplicated": false}
	case "importSession":
		created := managedCodex("codex-imported", "Recovered native session", "/work/import", "CODEX_STATUS_IDLE", "MANAGEMENT_STATE_MANAGED", ms())
		f.mu.Lock()
		f.codexes["codex-imported"] = created
		f.heads["codex-imported"] = 0
		f.workspaces["codex-imported"] = newWorkspaceFixture("ALLOWED", 1)
		f.mu.Unlock()
		result = map[string]any{"codex": cloneMap(created), "alreadyManaged": false, "historyComplete": true, "deduplicated": false}
	case "watchCodex":
		f.handleWatch(connectionID, p, requestID, payload)
		return
	case "unwatchCodex":
		id := text(payload["codexId"], "")
		f.mu.Lock()
		f.watches[connectionID][id] = false
		f.mu.Unlock()
		result = map[string]any{"codexId": id}
	case "listHistory":
		id := text(payload["codexId"], "")
		historyCodexID = id
		f.mu.Lock()
		historyError := f.historyErrors[id]
		materialized := f.materialized[id]
		firstPrompt := f.firstPrompts[id]
		handoff := f.historyHandoff[id]
		terminalTurn := cloneMap(f.terminalTurns[id])
		f.mu.Unlock()
		if terminalTurn != nil && handoff.delay > 0 {
			time.Sleep(handoff.delay)
		}
		if terminalTurn != nil && handoff.result == "error" {
			_ = p.send(response(requestID, "error", map[string]any{"code": "ERROR_CODE_INTERNAL_ERROR", "message": "fixture history handoff failed"}))
			f.recordHistoryReply(id)
			return
		}
		if historyError != "" {
			_ = p.send(response(requestID, "error", map[string]any{"code": "ERROR_CODE_INTERNAL_ERROR", "message": historyError}))
			f.recordHistoryReply(id)
			return
		}
		if id == "codex-created" && !materialized {
			message := unmaterializedHistoryError("thread-codex-created")
			_ = p.send(response(requestID, "error", map[string]any{"code": "ERROR_CODE_INTERNAL_ERROR", "message": message}))
			f.recordHistoryReply(id)
			return
		}
		turns := []any{}
		if id == "codex-alpha" {
			turns = append(turns, historyTurn())
		} else if id == "codex-created" {
			turns = append(turns, materializedTurn(firstPrompt))
		}
		if terminalTurn != nil && handoff.result != "omit" {
			turns = append(turns, terminalTurn)
		}
		historyIncomplete := id == "codex-alpha" || id == "codex-beta"
		reason := "history page bounded"
		if id == "codex-beta" {
			reason = "fixture history clipped"
		}
		result = map[string]any{"history": map[string]any{"codexId": id, "turns": turns, "page": map[string]any{}, "historyComplete": !historyIncomplete, "completeness": completeness(historyIncomplete, reason)}}
	case "startTurn":
		id := text(payload["codexId"], "codex-alpha")
		f.mu.Lock()
		var restored map[string]any
		if c := f.codexes[id]; c != nil && c["managementState"] == "MANAGEMENT_STATE_UNMANAGED" {
			c["managementState"] = "MANAGEMENT_STATE_MANAGED"
			c["managedUntilUnixMs"] = msOffset(120 * 60 * 1000)
			restored = cloneMap(c)
		}
		f.mu.Unlock()
		if restored != nil {
			f.emit(connectionID, id, map[string]any{"codexUpdated": map[string]any{"codex": restored}}, nil)
		}
		prompt := requestPrompt(payload)
		if id == "codex-created" {
			f.mu.Lock()
			f.materialized[id] = true
			f.firstPrompts[id] = prompt
			f.mu.Unlock()
			result = map[string]any{"turnId": "turn-materialized", "deduplicated": false}
			_ = p.send(response(requestID, operation, result))
			go f.emitMaterializedSequence(connectionID, id)
			return
		}
		if strings.HasPrefix(prompt, "History handoff") {
			result = map[string]any{"turnId": "turn-history-handoff", "deduplicated": false}
			_ = p.send(response(requestID, operation, result))
			go f.emitHistoryHandoffSequence(connectionID, id)
			return
		}
		if strings.HasPrefix(prompt, "Process presentation") {
			result = map[string]any{"turnId": "turn-process", "deduplicated": false}
			_ = p.send(response(requestID, operation, result))
			go f.emitProcessSequence(connectionID, id)
			return
		}
		result = map[string]any{"turnId": "turn-live", "deduplicated": false}
		_ = p.send(response(requestID, operation, result))
		go f.emitLiveSequence(connectionID, id, p)
		return
	case "interruptTurn":
		result = map[string]any{"turnId": text(payload["turnId"], "turn-live"), "deduplicated": false}
		_ = p.send(response(requestID, operation, result))
		f.emit(connectionID, text(payload["codexId"], "codex-alpha"), map[string]any{"turnUpdated": map[string]any{"turnId": text(payload["turnId"], "turn-live"), "status": "TURN_STATUS_INTERRUPTED", "completedAtUnixMs": ms()}}, nil)
		return
	case "respondApproval":
		approval := approvalState("APPROVAL_STATUS_ALLOWED")
		approval["resolvedDecision"] = text(payload["decision"], "APPROVAL_DECISION_ALLOW")
		approval["resolvedAtUnixMs"] = ms()
		result = map[string]any{"approval": approval, "deduplicated": false}
		_ = p.send(response(requestID, operation, result))
		f.emit(connectionID, text(payload["codexId"], "codex-beta"), map[string]any{"pendingRequestUpdated": map[string]any{"request": map[string]any{"approval": approval}}}, nil)
		return
	case "respondUserInput":
		input := userInputState(true)
		result = map[string]any{"request": input, "deduplicated": false}
		_ = p.send(response(requestID, operation, result))
		f.emit(connectionID, text(payload["codexId"], "codex-beta"), map[string]any{"pendingRequestUpdated": map[string]any{"request": map[string]any{"userInput": input}}}, nil)
		return
	case "unmanageCodex":
		id := text(payload["codexId"], "")
		f.mu.Lock()
		c := f.codexes[id]
		busy := c != nil && (c["status"] == "CODEX_STATUS_RUNNING" || c["status"] == "CODEX_STATUS_WAITING_FOR_APPROVAL" || c["status"] == "CODEX_STATUS_WAITING_FOR_USER_INPUT")
		if !busy && c != nil {
			c["managementState"] = "MANAGEMENT_STATE_UNMANAGED"
			c["managedUntilUnixMs"] = "0"
		}
		updated := cloneMap(c)
		f.mu.Unlock()
		if busy {
			_ = p.send(response(requestID, "error", map[string]any{"code": "ERROR_CODE_CODEX_BUSY", "message": "Codex has an active turn and cannot be unmanaged"}))
			return
		}
		result = map[string]any{"codex": updated, "deduplicated": false}
		f.emit(connectionID, id, map[string]any{"codexUpdated": map[string]any{"codex": updated}}, nil)
	case "renameCodex":
		id, title := text(payload["codexId"], ""), text(payload["title"], "")
		f.mu.Lock()
		codex := f.codexes[id]
		if codex != nil {
			codex["title"] = title
		}
		updated := cloneMap(codex)
		f.mu.Unlock()
		if updated == nil {
			_ = p.send(response(requestID, "error", map[string]any{"code": "ERROR_CODE_CODEX_NOT_FOUND", "message": "Codex not found"}))
			return
		}
		result = map[string]any{"codex": updated, "deduplicated": false}
		f.emit(connectionID, id, map[string]any{"codexUpdated": map[string]any{"codex": updated}}, nil)
	case "forgetCodex":
		id := text(payload["codexId"], "")
		f.mu.Lock()
		codex := f.codexes[id]
		if codex == nil {
			f.mu.Unlock()
			_ = p.send(response(requestID, "error", map[string]any{"code": "ERROR_CODE_CODEX_NOT_FOUND", "message": "Codex not found"}))
			return
		}
		if codex["managementState"] != "MANAGEMENT_STATE_UNMANAGED" {
			f.mu.Unlock()
			_ = p.send(response(requestID, "error", map[string]any{"code": "ERROR_CODE_CODEX_BUSY", "message": "Codex must be unmanaged before it can be forgotten"}))
			return
		}
		delete(f.codexes, id)
		delete(f.workspaces, id)
		delete(f.materialized, id)
		delete(f.firstPrompts, id)
		delete(f.historyErrors, id)
		delete(f.historyHandoff, id)
		delete(f.terminalTurns, id)
		f.mu.Unlock()
		result = map[string]any{"codexId": id, "deduplicated": false}
		_ = p.send(response(requestID, operation, result))
		f.emitForgotten(connectionID, id)
		return
	case "getWorkspace":
		id := text(payload["codexId"], "")
		f.mu.Lock()
		ws := f.workspaces[id]
		access := workspaceAccess(ws)
		f.mu.Unlock()
		if ws == nil {
			_ = p.send(response(requestID, "error", map[string]any{"code": "ERROR_CODE_NOT_FOUND", "message": "workspace not found"}))
			return
		}
		result = map[string]any{"codexId": id, "workspaceRoot": text(f.codexes[id]["cwd"], "/work/alpha"), "accessState": access}
	case "listWorkspaceEntries":
		id, dir := text(payload["codexId"], ""), text(payload["relativeDirectory"], "")
		f.mu.Lock()
		ws := f.workspaces[id]
		entries := workspaceEntries(ws, dir)
		f.mu.Unlock()
		if ws == nil {
			_ = p.send(response(requestID, "error", map[string]any{"code": "ERROR_CODE_NOT_FOUND", "message": "workspace not found"}))
			return
		}
		result = map[string]any{"codexId": id, "entries": entries, "page": map[string]any{}}
		if dir != "" {
			result["relativeDirectory"] = dir
		}
	case "readWorkspaceTextFile":
		id, path := text(payload["codexId"], ""), text(payload["relativePath"], "")
		f.mu.Lock()
		ws := f.workspaces[id]
		entry, body := workspaceText(ws, path)
		f.mu.Unlock()
		if entry == nil {
			_ = p.send(response(requestID, "error", map[string]any{"code": "ERROR_CODE_NOT_FOUND", "message": "text file not found: " + path}))
			return
		}
		result = map[string]any{"entry": entry, "utf8Text": body}
	case "writeWorkspaceTextFile":
		id, path := text(payload["codexId"], ""), text(payload["relativePath"], "")
		f.mu.Lock()
		ws := f.workspaces[id]
		entry, code, message := mutateWorkspaceText(ws, path, text(payload["utf8Text"], ""), text(payload["expectedRevision"], ""), text(payload["expectedQuiescenceToken"], ""), text(payload["condition"], "WORKSPACE_WRITE_CONDITION_UPSERT"))
		f.mu.Unlock()
		if code != "" {
			_ = p.send(response(requestID, "error", map[string]any{"code": code, "message": message}))
			return
		}
		result = map[string]any{"entry": entry, "deduplicated": false}
		f.emitWorkspaceState(connectionID, id)
	case "uploadWorkspaceEntry":
		id, path := text(payload["codexId"], ""), text(payload["destinationPath"], "")
		f.mu.Lock()
		ws := f.workspaces[id]
		entry, code, message := mutateWorkspaceBytes(ws, path, payload)
		f.mu.Unlock()
		if code != "" {
			_ = p.send(response(requestID, "error", map[string]any{"code": code, "message": message}))
			return
		}
		result = map[string]any{"entry": entry, "deduplicated": false}
		f.emitWorkspaceState(connectionID, id)
	case "downloadWorkspaceEntry":
		id, path := text(payload["codexId"], ""), text(payload["relativePath"], "")
		f.mu.Lock()
		ws := f.workspaces[id]
		entry, kind, filename, body, code, message := downloadWorkspace(ws, path)
		f.mu.Unlock()
		if code != "" {
			_ = p.send(response(requestID, "error", map[string]any{"code": code, "message": message}))
			return
		}
		result = map[string]any{"entry": entry, "kind": kind, "filename": filename, "content": base64.StdEncoding.EncodeToString(body)}
	default:
		_ = p.send(response(requestID, "error", map[string]any{"code": "ERROR_CODE_CAPABILITY_NOT_SUPPORTED", "message": "fixture does not implement " + operation}))
		return
	}
	_ = p.send(response(requestID, operation, result))
	if historyCodexID != "" {
		f.recordHistoryReply(historyCodexID)
	}
}

func (f *fixture) recordHistoryReply(id string) {
	f.mu.Lock()
	f.historyReplies[id]++
	f.mu.Unlock()
}

func (f *fixture) handleWatch(connectionID int, p *peer, requestID string, payload map[string]any) {
	id := text(payload["codexId"], "")
	f.mu.Lock()
	head := f.heads[id]
	run := f.hostRun
	_, hasCursor := payload["afterEventSeq"]
	afterRun := text(payload["afterHostRunId"], "")
	mode := "WATCH_MODE_RESET"
	reason := "WATCH_RESET_REASON_INITIAL_WATCH"
	after := uint64Value(payload["afterEventSeq"])
	if hasCursor && afterRun == fmt.Sprintf("web-fake-run-%d", run) {
		mode, reason = "WATCH_MODE_RESUMED", ""
	} else if hasCursor {
		reason = "WATCH_RESET_REASON_HOST_RESTARTED"
	}
	f.watches[connectionID][id] = true
	replay := make([]map[string]any, 0)
	if mode == "WATCH_MODE_RESUMED" {
		replay = f.eventsAfterLocked(id, after)
	}
	f.watchLog = append(f.watchLog, map[string]any{"connectionId": connectionID, "codexId": id, "mode": mode, "reason": reason, "afterEventSeq": payload["afterEventSeq"], "afterHostRunId": afterRun, "hostRunId": fmt.Sprintf("web-fake-run-%d", run), "replayedEvents": len(replay)})
	f.mu.Unlock()
	result := map[string]any{"codexId": id, "mode": mode, "headEventSeq": fmt.Sprint(head)}
	if mode == "WATCH_MODE_RESUMED" {
		result["replayFromEventSeq"] = fmt.Sprint(uint64Value(payload["afterEventSeq"]) + 1)
	} else {
		result["resetReason"] = reason
		result["resetView"] = f.currentView(id, head)
	}
	_ = p.send(response(requestID, "watchCodex", result))
	for _, event := range replay {
		_ = p.send(map[string]any{"event": event})
	}
}

func (f *fixture) eventsAfterLocked(id string, after uint64) []map[string]any {
	replay := make([]map[string]any, 0)
	for _, event := range f.events[id] {
		if uint64Value(event["eventSeq"]) > after {
			replay = append(replay, cloneMap(event))
		}
	}
	return replay
}

func (f *fixture) currentView(id string, head uint64) map[string]any {
	f.mu.Lock()
	c := cloneMap(f.codexes[id])
	access := workspaceAccess(f.workspaces[id])
	f.mu.Unlock()
	view := map[string]any{"codex": c, "pendingRequests": []any{}, "headEventSeq": fmt.Sprint(head), "generatedAtUnixMs": ms(), "completeness": completeness(id == "codex-beta", "current view clipped by fixture"), "workspaceAccessState": access}
	if id == "codex-beta" {
		view["activeTurn"] = map[string]any{"turnId": "turn-beta", "status": "TURN_STATUS_RUNNING", "startedAtUnixMs": ms(), "items": []any{}, "completeness": map[string]any{}, "provenance": "PROVENANCE_KIND_LIVE_WIRE"}
		view["pendingRequests"] = []any{map[string]any{"approval": approvalState("APPROVAL_STATUS_PENDING")}, map[string]any{"userInput": userInputState(false)}}
	}
	return view
}

func (f *fixture) emitLiveSequence(connectionID int, id string, p *peer) {
	time.Sleep(40 * time.Millisecond)
	c := codex(id, "Alpha workspace", "/work/alpha", "CODEX_STATUS_RUNNING", ms())
	f.emit(connectionID, id, map[string]any{"codexUpdated": map[string]any{"codex": c}}, nil)
	f.emit(connectionID, id, map[string]any{"turnUpdated": map[string]any{"turnId": "turn-live", "status": "TURN_STATUS_RUNNING", "startedAtUnixMs": ms()}}, nil)
	started := item("live-agent", "turn-live", "ITEM_STATUS_RUNNING", "agentMessage", map[string]any{"text": "Streaming "})
	f.emit(connectionID, id, map[string]any{"itemStarted": map[string]any{"item": started}}, nil)
	f.emit(connectionID, id, map[string]any{"itemDelta": map[string]any{"turnId": "turn-live", "itemId": "live-agent", "chunkSeq": "1", "text": "answer"}}, nil)
	updated := item("live-agent", "turn-live", "ITEM_STATUS_RUNNING", "agentMessage", map[string]any{"text": "Streaming answer updated"})
	f.emit(connectionID, id, map[string]any{"itemUpdated": map[string]any{"item": updated}}, nil)
	completed := item("live-agent", "turn-live", "ITEM_STATUS_COMPLETED", "agentMessage", map[string]any{"text": "Streaming answer complete"})
	f.emit(connectionID, id, map[string]any{"itemCompleted": map[string]any{"item": completed}}, map[string]any{"incomplete": true, "originalSizeBytes": "4096", "reason": "live output clipped"})
	f.emit(connectionID, id, map[string]any{"pendingRequestUpdated": map[string]any{"request": map[string]any{"approval": approvalState("APPROVAL_STATUS_PENDING")}}}, nil)
	f.emit(connectionID, id, map[string]any{"warningRaised": map[string]any{"warning": map[string]any{"code": "WARNING_CODE_HISTORY_IMPORT_INCOMPLETE", "message": "Live output was truncated", "metadata": map[string]any{"source": "fixture"}}}}, nil)
}

func (f *fixture) emitMaterializedSequence(connectionID int, id string) {
	time.Sleep(40 * time.Millisecond)
	f.emit(connectionID, id, map[string]any{"turnUpdated": map[string]any{"turnId": "turn-materialized", "status": "TURN_STATUS_RUNNING", "startedAtUnixMs": ms()}}, nil)
	time.Sleep(40 * time.Millisecond)
	f.emit(connectionID, id, map[string]any{"turnUpdated": map[string]any{"turnId": "turn-materialized", "status": "TURN_STATUS_COMPLETED", "completedAtUnixMs": ms()}}, nil)
}

func (f *fixture) emitHistoryHandoffSequence(connectionID int, id string) {
	turnID := "turn-history-handoff"
	commandID := "handoff-command"
	toolID := "handoff-tool"
	f.emit(connectionID, id, map[string]any{"turnUpdated": map[string]any{"turnId": turnID, "status": "TURN_STATUS_RUNNING", "startedAtUnixMs": ms()}}, nil)
	command := item(commandID, turnID, "ITEM_STATUS_RUNNING", "command", map[string]any{"argv": []any{"bash", "-lc", "printf handoff-output"}, "cwd": "/work/alpha", "output": ""})
	f.emit(connectionID, id, map[string]any{"itemStarted": map[string]any{"item": command}}, nil)
	f.emit(connectionID, id, map[string]any{"itemDelta": map[string]any{"turnId": turnID, "itemId": commandID, "chunkSeq": "1", "commandOutput": map[string]any{"stream": "OUTPUT_STREAM_STDOUT", "text": "live bash output\n"}}}, nil)
	command = item(commandID, turnID, "ITEM_STATUS_COMPLETED", "command", map[string]any{"argv": []any{"bash", "-lc", "printf handoff-output"}, "cwd": "/work/alpha", "output": "live bash output\n", "exitCode": 0, "hasExitCode": true})
	f.emit(connectionID, id, map[string]any{"itemCompleted": map[string]any{"item": command}}, nil)
	tool := item(toolID, turnID, "ITEM_STATUS_RUNNING", "tool", map[string]any{"toolName": "inspect_workspace", "summary": "Inspect project files", "resultSummary": "tool result from live stream"})
	f.emit(connectionID, id, map[string]any{"itemStarted": map[string]any{"item": tool}}, nil)
	time.Sleep(200 * time.Millisecond)
	tool = item(toolID, turnID, "ITEM_STATUS_COMPLETED", "tool", map[string]any{"toolName": "inspect_workspace", "summary": "Inspect project files", "resultSummary": "tool result from live stream"})
	f.emit(connectionID, id, map[string]any{"itemCompleted": map[string]any{"item": tool}}, nil)
	// Keep the live tool/result observable before the terminal/history handoff;
	// the browser test opens both disclosures during this window.
	time.Sleep(800 * time.Millisecond)
	thinHistoryTurn := map[string]any{
		"turnId": turnID, "status": "TURN_STATUS_COMPLETED", "startedAtUnixMs": msOffset(-300), "completedAtUnixMs": ms(),
		"items":        []any{item("handoff-final-agent", turnID, "ITEM_STATUS_COMPLETED", "agentMessage", map[string]any{"text": "Final agent message from thin history"})},
		"completeness": map[string]any{}, "provenance": "PROVENANCE_KIND_LIVE_WIRE",
	}
	f.mu.Lock()
	f.terminalTurns[id] = cloneMap(thinHistoryTurn)
	f.mu.Unlock()
	f.emit(connectionID, id, map[string]any{"turnUpdated": map[string]any{"turnId": turnID, "status": "TURN_STATUS_COMPLETED", "completedAtUnixMs": thinHistoryTurn["completedAtUnixMs"]}}, nil)
}

func (f *fixture) emitProcessSequence(connectionID int, id string) {
	turnID := "turn-process"
	f.emit(connectionID, id, map[string]any{"turnUpdated": map[string]any{"turnId": turnID, "status": "TURN_STATUS_RUNNING", "startedAtUnixMs": ms()}}, nil)
	steps := []map[string]any{
		item("process-command-1", turnID, "ITEM_STATUS_COMPLETED", "command", map[string]any{"argv": []any{"bash", "-lc", "echo process-1"}, "cwd": "/work/alpha", "output": "process output 1\n", "exitCode": 0, "hasExitCode": true}),
		item("process-tool-2", turnID, "ITEM_STATUS_COMPLETED", "tool", map[string]any{"toolName": "process_tool_2", "summary": "Completed tool step 2", "resultSummary": "tool result 2"}),
		item("process-command-3", turnID, "ITEM_STATUS_COMPLETED", "command", map[string]any{"argv": []any{"bash", "-lc", "echo process-3"}, "cwd": "/work/alpha", "output": "process output 3\n", "exitCode": 0, "hasExitCode": true}),
		item("process-tool-4", turnID, "ITEM_STATUS_COMPLETED", "tool", map[string]any{"toolName": "process_tool_4", "summary": "Completed tool step 4", "resultSummary": "tool result 4"}),
		item("process-command-5", turnID, "ITEM_STATUS_COMPLETED", "command", map[string]any{"argv": []any{"bash", "-lc", "echo process-5"}, "cwd": "/work/alpha", "output": "process output 5\n", "exitCode": 0, "hasExitCode": true}),
	}
	for _, step := range steps {
		f.emit(connectionID, id, map[string]any{"itemCompleted": map[string]any{"item": step}}, nil)
	}
	running := item("process-running-command", turnID, "ITEM_STATUS_RUNNING", "command", map[string]any{"argv": []any{"bash", "-lc", "echo still-running"}, "cwd": "/work/alpha", "output": "running output remains visible\n"})
	f.emit(connectionID, id, map[string]any{"itemStarted": map[string]any{"item": running}}, nil)
	failed := item("process-failed-tool", turnID, "ITEM_STATUS_FAILED", "tool", map[string]any{"toolName": "failed_process_tool", "summary": "Failed tool must remain expanded", "resultSummary": "failed tool diagnostic"})
	f.emit(connectionID, id, map[string]any{"itemCompleted": map[string]any{"item": failed}}, nil)
	files := item("process-files", turnID, "ITEM_STATUS_COMPLETED", "fileChange", map[string]any{"changes": []any{map[string]any{"path": "src/process-demo.js", "kind": "FILE_CHANGE_KIND_MODIFIED"}}, "unifiedDiff": "@@ process demo @@\n-old process\n+new process"})
	f.emit(connectionID, id, map[string]any{"itemCompleted": map[string]any{"item": files}}, nil)
	final := item("process-final-agent", turnID, "ITEM_STATUS_COMPLETED", "agentMessage", map[string]any{"text": "## Final process answer\n\n- **Done** with [details](https://example.com/process)"})
	f.emit(connectionID, id, map[string]any{"itemCompleted": map[string]any{"item": final}}, nil)
}

func (f *fixture) emit(connectionID int, id string, body map[string]any, complete map[string]any) {
	f.mu.Lock()
	event := f.appendEventLocked(id, body, complete)
	peer := f.peers[connectionID]
	watched := f.watches[connectionID][id]
	f.mu.Unlock()
	if peer == nil || !watched {
		return
	}
	_ = peer.send(map[string]any{"event": event})
}

// emitForgotten sends the terminal event once to the affected Watch, then
// closes that fixture-side watch without disturbing other Codex streams on the
// shared WebSocket.
func (f *fixture) emitForgotten(connectionID int, id string) {
	f.mu.Lock()
	event := f.appendEventLocked(id, map[string]any{"codexForgotten": map[string]any{}}, nil)
	peer := f.peers[connectionID]
	watched := f.watches[connectionID][id]
	f.watches[connectionID][id] = false
	f.mu.Unlock()
	if peer != nil && watched {
		_ = peer.send(map[string]any{"event": event})
	}
	if watched {
		f.mu.Lock()
		f.forgottenWatches = append(f.forgottenWatches, map[string]any{"connectionId": connectionID, "codexId": id, "eventSeq": event["eventSeq"]})
		f.mu.Unlock()
	}
}

func (f *fixture) appendEventLocked(id string, body map[string]any, complete map[string]any) map[string]any {
	f.heads[id]++
	event := map[string]any{"codexId": id, "eventSeq": fmt.Sprint(f.heads[id]), "occurredAtUnixMs": ms()}
	for key, value := range body {
		event[key] = value
	}
	if complete != nil {
		event["completeness"] = complete
	}
	f.events[id] = append(f.events[id], cloneMap(event))
	return event
}

func (f *fixture) adminState(w http.ResponseWriter, _ *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	writeJSON(w, map[string]any{"hostRunId": fmt.Sprintf("web-fake-run-%d", f.hostRun), "connectionsOpened": f.connection, "activeConnections": len(f.peers), "requests": f.requests, "watchLog": f.watchLog, "clientHello": f.clientHello, "pongs": f.pongs, "foregroundPongs": f.foregroundPongs, "forgottenWatches": f.forgottenWatches, "historyReplies": f.historyReplies, "codexes": f.codexes, "heads": f.heads, "workspace": workspaceStates(f.workspaces)})
}

func (f *fixture) adminDisconnect(w http.ResponseWriter, _ *http.Request) {
	f.closePeers(false)
	w.WriteHeader(http.StatusNoContent)
}

func (f *fixture) adminRestart(w http.ResponseWriter, _ *http.Request) {
	f.mu.Lock()
	f.hostRun++
	f.mu.Unlock()
	f.closePeers(false)
	w.WriteHeader(http.StatusNoContent)
}

func (f *fixture) adminMalformed(w http.ResponseWriter, _ *http.Request) {
	f.mu.Lock()
	peers := make([]*peer, 0, len(f.peers))
	for _, p := range f.peers {
		peers = append(peers, p)
	}
	f.mu.Unlock()
	for _, p := range peers {
		p.mu.Lock()
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		_ = p.conn.Write(ctx, websocket.MessageText, []byte("{"))
		cancel()
		p.mu.Unlock()
	}
	w.WriteHeader(http.StatusNoContent)
}

func (f *fixture) adminFailNext(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	f.nextError = r.URL.Query().Get("operation")
	f.mu.Unlock()
	w.WriteHeader(http.StatusNoContent)
}

func (f *fixture) adminEmitOffline(w http.ResponseWriter, r *http.Request) {
	id := r.URL.Query().Get("codexId")
	if id == "" {
		id = "codex-alpha"
	}
	message := r.URL.Query().Get("message")
	if message == "" {
		message = "Event produced while the browser was disconnected"
	}
	f.mu.Lock()
	warning := map[string]any{"code": "WARNING_CODE_RUNTIME_RESTARTED", "message": message, "metadata": map[string]any{"source": "offline-fixture"}}
	if codex := f.codexes[id]; codex != nil {
		warnings, _ := codex["warnings"].([]any)
		codex["warnings"] = append(warnings, warning)
	}
	event := f.appendEventLocked(id, map[string]any{"warningRaised": map[string]any{"warning": warning}}, nil)
	f.mu.Unlock()
	writeJSON(w, event)
}

func (f *fixture) adminHistoryError(w http.ResponseWriter, r *http.Request) {
	id := r.URL.Query().Get("codexId")
	message := r.URL.Query().Get("message")
	f.mu.Lock()
	if message == "" {
		delete(f.historyErrors, id)
	} else {
		f.historyErrors[id] = message
	}
	f.mu.Unlock()
	w.WriteHeader(http.StatusNoContent)
}

func (f *fixture) adminHistoryHandoff(w http.ResponseWriter, r *http.Request) {
	id := r.URL.Query().Get("codexId")
	if id == "" {
		id = "codex-alpha"
	}
	delayMS, err := strconv.Atoi(r.URL.Query().Get("delayMs"))
	if err != nil || delayMS < 0 {
		delayMS = 900
	}
	result := r.URL.Query().Get("result")
	if result != "include" && result != "omit" && result != "error" {
		result = "include"
	}
	f.mu.Lock()
	f.historyHandoff[id] = historyHandoff{delay: time.Duration(delayMS) * time.Millisecond, result: result}
	delete(f.terminalTurns, id)
	f.mu.Unlock()
	w.WriteHeader(http.StatusNoContent)
}

func (f *fixture) adminEmitWarningNoise(w http.ResponseWriter, _ *http.Request) {
	warnings := []map[string]any{
		{"code": "WARNING_CODE_UNSPECIFIED", "message": `unmapped app-server event mcpServer/startupStatus/updated: {"server":"demo","status":"ready"}`, "metadata": map[string]any{"source": "app-server"}},
		{"code": "WARNING_CODE_UNSPECIFIED", "message": `unmapped app-server event thread/goal/cleared: {"threadId":"thread-codex-alpha"}`, "metadata": map[string]any{"source": "app-server"}},
		{"code": "WARNING_CODE_UNSPECIFIED", "message": `unmapped app-server event item/custom/updated: {"itemId":"custom-1"}`, "metadata": map[string]any{"source": "app-server"}},
		{"code": "WARNING_CODE_RUNTIME_RESTARTED", "message": "Runtime restarted while processing the turn", "metadata": map[string]any{"source": "host"}},
	}
	for _, warning := range warnings {
		for range 2 {
			f.broadcast("codex-alpha", map[string]any{"warningRaised": map[string]any{"warning": warning}}, nil)
		}
	}
	w.WriteHeader(http.StatusNoContent)
}

// adminManagement drives the three lease states in Chromium tests without
// waiting for a real 90 minute clock. state is managed, expiring, or unmanaged.
func (f *fixture) adminManagement(w http.ResponseWriter, r *http.Request) {
	id, state := r.URL.Query().Get("codexId"), r.URL.Query().Get("state")
	if id == "" {
		id = "codex-alpha"
	}
	states := map[string]string{"managed": "MANAGEMENT_STATE_MANAGED", "expiring": "MANAGEMENT_STATE_EXPIRING_SOON", "unmanaged": "MANAGEMENT_STATE_UNMANAGED"}
	management, ok := states[state]
	if !ok {
		http.Error(w, "unknown management state", http.StatusBadRequest)
		return
	}
	f.mu.Lock()
	c := f.codexes[id]
	if c != nil {
		c["managementState"] = management
		if management == "MANAGEMENT_STATE_UNMANAGED" {
			c["managedUntilUnixMs"] = "0"
		} else if management == "MANAGEMENT_STATE_EXPIRING_SOON" {
			c["managedUntilUnixMs"] = msOffset(30 * 60 * 1000)
		} else {
			c["managedUntilUnixMs"] = msOffset(120 * 60 * 1000)
		}
	}
	updated := cloneMap(c)
	f.mu.Unlock()
	if updated == nil {
		http.Error(w, "unknown codex", http.StatusNotFound)
		return
	}
	f.broadcast(id, map[string]any{"codexUpdated": map[string]any{"codex": updated}}, nil)
	if management == "MANAGEMENT_STATE_EXPIRING_SOON" {
		f.broadcast(id, map[string]any{"warningRaised": map[string]any{"warning": map[string]any{"code": "WARNING_CODE_MANAGEMENT_EXPIRING_SOON", "message": "Management lease expires soon", "managedUntilUnixMs": updated["managedUntilUnixMs"]}}}, nil)
	}
	w.WriteHeader(http.StatusNoContent)
}

func (f *fixture) adminWorkspaceAccess(w http.ResponseWriter, r *http.Request) {
	id, state := r.URL.Query().Get("codexId"), r.URL.Query().Get("state")
	if id == "" {
		id = "codex-alpha"
	}
	f.mu.Lock()
	ws := f.workspaces[id]
	if ws != nil {
		ws.access["mutationStatus"] = "WORKSPACE_MUTATION_STATUS_" + strings.ToUpper(state)
		if state == "busy" {
			ws.access["activeAgentCount"] = 2
			delete(ws.access, "quiescenceToken")
		} else {
			ws.access["activeAgentCount"] = 0
			ws.access["quiescenceToken"] = fmt.Sprintf("q-%d", uint64Value(ws.access["generation"])+1)
		}
		ws.access["generation"] = fmt.Sprint(uint64Value(ws.access["generation"]) + 1)
		ws.access["observedAtUnixMs"] = ms()
	}
	access := workspaceAccess(ws)
	f.mu.Unlock()
	if access == nil {
		http.Error(w, "unknown codex", http.StatusNotFound)
		return
	}
	f.broadcast(id, map[string]any{"workspaceAccessStateUpdated": map[string]any{"accessState": access}}, nil)
	w.WriteHeader(http.StatusNoContent)
}

func (f *fixture) adminPing(w http.ResponseWriter, _ *http.Request) {
	f.mu.Lock()
	peers := make([]*peer, 0, len(f.peers))
	for _, p := range f.peers {
		peers = append(peers, p)
	}
	f.mu.Unlock()
	for _, p := range peers {
		_ = p.send(map[string]any{"ping": map[string]any{"nonce": "42", "sentAtUnixMs": ms()}})
	}
	w.WriteHeader(http.StatusNoContent)
}

func (f *fixture) broadcast(id string, body map[string]any, complete map[string]any) {
	f.mu.Lock()
	event := f.appendEventLocked(id, body, complete)
	peers := make([]*peer, 0)
	for connectionID, peer := range f.peers {
		if f.watches[connectionID][id] {
			peers = append(peers, peer)
		}
	}
	f.mu.Unlock()
	for _, peer := range peers {
		_ = peer.send(map[string]any{"event": event})
	}
}

func (f *fixture) closePeers(restart bool) {
	f.mu.Lock()
	peers := make([]*peer, 0, len(f.peers))
	for _, p := range f.peers {
		peers = append(peers, p)
	}
	f.mu.Unlock()
	for _, p := range peers {
		_ = p.conn.Close(websocket.StatusInternalError, "fixture disconnect")
	}
}

func historyTurn() map[string]any {
	items := []any{
		item("user-1", "turn-history", "ITEM_STATUS_COMPLETED", "userMessage", map[string]any{"input": []any{map[string]any{"text": map[string]any{"text": "Inspect the browser client"}}}}),
		withCompleteness(item("agent-1", "turn-history", "ITEM_STATUS_COMPLETED", "agentMessage", map[string]any{"text": "The browser client is ready. [打开 README.md](http://fixture.test/work/alpha/README.md)"}), map[string]any{"incomplete": true, "originalSizeBytes": "2048", "reason": "item history partial"}),
		item("reason-1", "turn-history", "ITEM_STATUS_COMPLETED", "reasoningSummary", map[string]any{"text": "Checked the protocol flow."}),
		item("plan-1", "turn-history", "ITEM_STATUS_COMPLETED", "plan", map[string]any{"steps": []any{map[string]any{"text": "Connect to Host", "status": "completed"}, map[string]any{"text": "Render sessions", "status": "in_progress"}}}),
		item("command-1", "turn-history", "ITEM_STATUS_COMPLETED", "command", map[string]any{"argv": []any{"go", "test", "./..."}, "cwd": "/work/alpha", "output": "ok all packages", "exitCode": 0, "hasExitCode": true}),
		item("tool-1", "turn-history", "ITEM_STATUS_COMPLETED", "tool", map[string]any{"toolName": "read_file", "summary": "Read source", "resultSummary": "42 lines"}),
		item("files-1", "turn-history", "ITEM_STATUS_COMPLETED", "fileChange", map[string]any{"changes": []any{map[string]any{"path": "web/src/App.jsx", "kind": "FILE_CHANGE_KIND_MODIFIED"}}, "unifiedDiff": "@@ -1 +1 @@\n-old\n+new"}),
	}
	return map[string]any{"turnId": "turn-history", "status": "TURN_STATUS_COMPLETED", "startedAtUnixMs": msOffset(-2000), "completedAtUnixMs": msOffset(-1000), "items": items, "completeness": map[string]any{"truncated": true, "originalSizeBytes": "16384", "reason": "turn history clipped"}, "provenance": "PROVENANCE_KIND_IMPORTED_HISTORY"}
}

func materializedTurn(prompt string) map[string]any {
	if prompt == "" {
		prompt = "First materializing message"
	}
	return map[string]any{
		"turnId": "turn-materialized", "status": "TURN_STATUS_COMPLETED",
		"startedAtUnixMs": msOffset(-100), "completedAtUnixMs": ms(),
		"items": []any{
			item("materialized-user", "turn-materialized", "ITEM_STATUS_COMPLETED", "userMessage", map[string]any{"input": []any{map[string]any{"text": map[string]any{"text": prompt}}}}),
			item("materialized-agent", "turn-materialized", "ITEM_STATUS_COMPLETED", "agentMessage", map[string]any{"text": "The new thread is now materialized."}),
		},
		"completeness": map[string]any{}, "provenance": "PROVENANCE_KIND_LIVE_WIRE",
	}
}

func directoryListing(parent string) ([]any, string, string) {
	switch parent {
	case "/", "/work":
		return []any{
			map[string]any{"name": "alpha", "path": "/work/alpha"},
			map[string]any{"name": "projects", "path": "/work/projects"},
		}, "", ""
	case "/work/projects":
		return []any{
			map[string]any{"name": "demo", "path": "/work/projects/demo"},
			map[string]any{"name": "empty", "path": "/work/projects/empty"},
			map[string]any{"name": "import", "path": "/work/projects/import"},
			map[string]any{"name": "managed", "path": "/work/projects/managed"},
		}, "", ""
	case "/work/projects/demo":
		return []any{map[string]any{"name": "src", "path": "/work/projects/demo/src"}}, "", ""
	case "/work/projects/demo/src", "/work/projects/empty", "/work/projects/import", "/work/projects/managed", "/work/alpha", "/work/import":
		return []any{}, "", ""
	case "/home/test/123":
		return nil, "ERROR_CODE_DIRECTORY_NOT_FOUND", "directory does not exist: /home/test/123"
	case "/work/forbidden":
		return nil, "ERROR_CODE_DIRECTORY_NOT_ACCESSIBLE", "directory is not accessible: /work/forbidden"
	default:
		return nil, "ERROR_CODE_DIRECTORY_NOT_FOUND", "directory not found: " + parent
	}
}

func sessionCandidates(cwd string) []any {
	switch cwd {
	case "/work/projects/import", "/work/import":
		return []any{sessionCandidate("native-session-7", cwd, "Recovered native session", "SESSION_AVAILABILITY_RESUMABLE", "")}
	case "/work/projects/managed":
		return []any{sessionCandidate("managed-session-4", cwd, "Already managed session", "SESSION_AVAILABILITY_ALREADY_MANAGED", "codex-beta")}
	default:
		return []any{}
	}
}

func sessionCandidate(id, cwd, title, availability, managedCodexID string) map[string]any {
	candidate := map[string]any{
		"sessionId": id, "cwd": cwd, "title": title, "preview": "continue the earlier task", "source": "rollout",
		"createdAtUnixMs": ms(), "updatedAtUnixMs": ms(), "availability": availability, "completeness": map[string]any{},
	}
	if managedCodexID != "" {
		candidate["managedCodexId"] = managedCodexID
	}
	return candidate
}

func approvalState(status string) map[string]any {
	return map[string]any{"approvalId": "approval-7", "turnId": "turn-beta", "itemId": "command-beta", "kind": "command", "status": status, "title": "Run browser tests", "explanation": "The fixture requests approval", "command": []any{"npm", "test"}, "allowedDecisions": []any{"APPROVAL_DECISION_ALLOW", "APPROVAL_DECISION_DENY"}, "createdAtUnixMs": ms()}
}

func userInputState(resolved bool) map[string]any {
	value := map[string]any{"userInputRequestId": "input-7", "turnId": "turn-beta", "itemId": "question-beta", "resolved": resolved, "createdAtUnixMs": ms(), "questions": []any{
		map[string]any{"questionId": "environment", "header": "Environment", "prompt": "Where should it run?", "options": []any{map[string]any{"optionId": "local", "label": "Local", "description": "Use this Host"}, map[string]any{"optionId": "docker", "label": "Docker", "description": "Use a container"}}, "allowsMultiple": false, "allowsFreeForm": true},
		map[string]any{"questionId": "tests", "header": "Tests", "prompt": "Which suites?", "options": []any{map[string]any{"optionId": "unit", "label": "Unit"}, map[string]any{"optionId": "browser", "label": "Browser"}}, "allowsMultiple": true, "allowsFreeForm": false},
	}, "completeness": map[string]any{}}
	if resolved {
		value["resolvedAtUnixMs"] = ms()
	}
	return value
}

func item(id, turn, status, kind string, content any) map[string]any {
	return map[string]any{"itemId": id, "turnId": turn, "status": status, kind: content, "completeness": map[string]any{}, "provenance": "PROVENANCE_KIND_LIVE_WIRE"}
}

func withCompleteness(value map[string]any, completeness map[string]any) map[string]any {
	value["completeness"] = completeness
	return value
}

func codex(id, title, cwd, status, activity string) map[string]any {
	return managedCodex(id, title, cwd, status, "MANAGEMENT_STATE_MANAGED", activity)
}

func managedCodex(id, title, cwd, status, management, activity string) map[string]any {
	deadline := msOffset(120 * 60 * 1000)
	if management == "MANAGEMENT_STATE_UNMANAGED" {
		deadline = "0"
	}
	return map[string]any{"codexId": id, "threadId": "thread-" + id, "cwd": cwd, "title": title, "origin": "CODEX_ORIGIN_REMOTE_CREATED", "status": status, "createdAtUnixMs": activity, "lastActivityAtUnixMs": activity, "managementState": management, "managedUntilUnixMs": deadline}
}

func serverHello(connection, run int) map[string]any {
	return map[string]any{"serverHello": map[string]any{"connectionId": fmt.Sprintf("web-conn-%d", connection), "hostId": "web-fake-host", "hostRunId": fmt.Sprintf("web-fake-run-%d", run), "protocolVersion": map[string]any{"major": 1, "minor": 1, "patch": 2}, "hostVersion": "fixture-1.1.2", "hostStatus": "HOST_STATUS_READY", "runtime": runtimeInfo(), "capabilities": capabilities(), "heartbeatIntervalMs": "1000", "connectionTimeoutMs": "5000", "maxFrameBytes": "1048576"}}
}

func hostInfo() map[string]any {
	return map[string]any{"hostId": "web-fake-host", "name": "Browser Fake Host", "status": "HOST_STATUS_READY", "hostVersion": "fixture-1.1.2", "runtime": runtimeInfo(), "startedAtUnixMs": msOffset(-10000)}
}
func runtimeInfo() map[string]any {
	return map[string]any{"status": "RUNTIME_STATUS_READY", "codexVersion": "fixture-codex", "appServerVersion": "fixture-app-server", "startedAtUnixMs": msOffset(-9000), "restartCount": "0"}
}
func capabilities() map[string]any {
	return map[string]any{"featureIds": []any{"watch", "approval", "user-input", "management-lease", "workspace"}, "models": []any{"fixture-model"}, "modes": []any{"default"}, "approvalPolicies": []any{"on-request"}, "sessionSourceKinds": []any{"rollout"}, "maxWatchesPerConnection": 16, "maxPageSize": 100, "workspace": map[string]any{"maxTextFileBytes": "65536", "maxInlineUploadBytes": "32768", "maxInlineDownloadBytes": "32768", "maxArchiveExpandedBytes": "131072", "maxArchiveEntryCount": 20}}
}
func completeness(incomplete bool, reason string) map[string]any {
	if !incomplete {
		return map[string]any{}
	}
	return map[string]any{"incomplete": true, "truncated": true, "originalSizeBytes": "8192", "reason": reason}
}
func response(id, operation string, payload any) map[string]any {
	return map[string]any{"response": map[string]any{"requestId": id, "respondedAtUnixMs": ms(), operation: payload}}
}
func ms() string                  { return fmt.Sprint(time.Now().UnixMilli()) }
func msOffset(delta int64) string { return fmt.Sprint(time.Now().UnixMilli() + delta) }
func text(value any, fallback string) string {
	if s, ok := value.(string); ok && s != "" {
		return s
	}
	return fallback
}
func uint64Value(value any) uint64 { var n uint64; fmt.Sscan(fmt.Sprint(value), &n); return n }

func mapValue(value map[string]any, outer, inner string) any {
	nested, _ := value[outer].(map[string]any)
	return nested[inner]
}

func sliceValue(value any) []any {
	items, _ := value.([]any)
	return items
}

func newWorkspaceFixture(status string, generation uint64) *workspaceFixture {
	access := map[string]any{"mutationStatus": "WORKSPACE_MUTATION_STATUS_" + status, "activeAgentCount": 0, "quiescenceToken": fmt.Sprintf("q-%d", generation), "observedAtUnixMs": ms(), "generation": fmt.Sprint(generation)}
	if status == "BUSY" {
		access["activeAgentCount"] = 2
		delete(access, "quiescenceToken")
	}
	entries := map[string]map[string]any{
		"README.md":  workspaceEntry("README.md", "README.md", "WORKSPACE_ENTRY_KIND_REGULAR_FILE", 28, "rev-readme-1", true, true),
		"src":        workspaceEntry("src", "src", "WORKSPACE_ENTRY_KIND_DIRECTORY", 0, "rev-src-1", false, false),
		"src/app.js": workspaceEntry("src/app.js", "app.js", "WORKSPACE_ENTRY_KIND_REGULAR_FILE", 21, "rev-app-1", true, true),
	}
	contents := map[string]string{"README.md": "# Alpha workspace\n\nfixture\n", "src/app.js": "export const app = 1;\n"}
	stored := map[string][]byte{}
	for path, body := range contents {
		stored[path] = []byte(body)
	}
	return &workspaceFixture{access: access, entries: entries, text: contents, bytes: stored}
}

func workspaceEntry(path, name, kind string, size uint64, revision string, viewable, editable bool) map[string]any {
	return map[string]any{"relativePath": path, "name": name, "kind": kind, "sizeBytes": fmt.Sprint(size), "modifiedAtUnixMs": ms(), "revision": revision, "textViewable": viewable, "textEditable": editable}
}

func workspaceAccess(ws *workspaceFixture) map[string]any {
	if ws == nil {
		return nil
	}
	return cloneMap(ws.access)
}

func workspaceStates(all map[string]*workspaceFixture) map[string]any {
	result := map[string]any{}
	for id, ws := range all {
		result[id] = workspaceAccess(ws)
	}
	return result
}

func workspaceEntries(ws *workspaceFixture, dir string) []any {
	if ws == nil {
		return nil
	}
	prefix := ""
	if dir != "" {
		prefix = strings.TrimSuffix(dir, "/") + "/"
	}
	result := []any{}
	for path, entry := range ws.entries {
		if prefix != "" && strings.TrimPrefix(path, prefix) == path {
			continue
		}
		if strings.Contains(strings.TrimPrefix(path, prefix), "/") {
			continue
		}
		result = append(result, cloneMap(entry))
	}
	sort.Slice(result, func(i, j int) bool {
		return text(result[i].(map[string]any)["relativePath"], "") < text(result[j].(map[string]any)["relativePath"], "")
	})
	return result
}

func workspaceText(ws *workspaceFixture, path string) (map[string]any, string) {
	if ws == nil {
		return nil, ""
	}
	entry := ws.entries[path]
	if entry == nil || !entry["textViewable"].(bool) {
		return nil, ""
	}
	return cloneMap(entry), ws.text[path]
}

func mutateWorkspaceText(ws *workspaceFixture, path, body, expectedRevision, token, condition string) (map[string]any, string, string) {
	if code, message := checkWorkspaceMutation(ws, path, expectedRevision, token, condition, "WORKSPACE_ENTRY_KIND_REGULAR_FILE"); code != "" {
		return nil, code, message
	}
	revision := fmt.Sprintf("rev-%s-%d", strings.ReplaceAll(path, "/", "-"), uint64Value(ws.access["generation"])+1)
	entry := workspaceEntry(path, filepath.Base(path), "WORKSPACE_ENTRY_KIND_REGULAR_FILE", uint64(len(body)), revision, true, true)
	ws.entries[path], ws.text[path] = entry, body
	ws.bytes[path] = []byte(body)
	advanceWorkspace(ws)
	return cloneMap(entry), "", ""
}

func mutateWorkspaceBytes(ws *workspaceFixture, path string, payload map[string]any) (map[string]any, string, string) {
	if ws == nil {
		return nil, "ERROR_CODE_CODEX_NOT_FOUND", "workspace not found"
	}
	content, err := base64.StdEncoding.DecodeString(text(payload["content"], ""))
	if err != nil {
		return nil, "ERROR_CODE_INVALID_REQUEST", "workspace upload content must be ProtoJSON base64"
	}
	if uint64(len(content)) > 32768 {
		return nil, "ERROR_CODE_WORKSPACE_UPLOAD_TOO_LARGE", "inline upload exceeds fixture limit"
	}
	if _, ok := payload["condition"]; ok {
		return nil, "ERROR_CODE_INVALID_REQUEST", "upload condition is reserved in protocol v1.1.2"
	}
	if _, ok := payload["expectedRevision"]; ok {
		return nil, "ERROR_CODE_INVALID_REQUEST", "upload expectedRevision is reserved in protocol v1.1.2"
	}
	token := text(payload["expectedQuiescenceToken"], "")
	if text(payload["kind"], "") == "WORKSPACE_UPLOAD_KIND_ZIP_DIRECTORY" {
		return mutateWorkspaceZip(ws, path, content, token)
	}
	if code, message := checkWorkspaceUploadTarget(ws, path, token, "WORKSPACE_ENTRY_KIND_REGULAR_FILE"); code != "" {
		return nil, code, message
	}
	entry := workspaceEntry(path, filepath.Base(path), "WORKSPACE_ENTRY_KIND_REGULAR_FILE", uint64(len(content)), fmt.Sprintf("rev-upload-%d", uint64Value(ws.access["generation"])+1), utf8.Valid(content), utf8.Valid(content))
	ws.entries[path], ws.bytes[path] = entry, append([]byte(nil), content...)
	if utf8.Valid(content) {
		ws.text[path] = string(content)
	} else {
		delete(ws.text, path)
	}
	advanceWorkspace(ws)
	return cloneMap(entry), "", ""
}

func mutateWorkspaceZip(ws *workspaceFixture, destination string, content []byte, token string) (map[string]any, string, string) {
	if code, message := checkWorkspaceUploadTarget(ws, destination, token, "WORKSPACE_ENTRY_KIND_DIRECTORY"); code != "" {
		return nil, code, message
	}
	reader, err := zip.NewReader(bytes.NewReader(content), int64(len(content)))
	if err != nil {
		return nil, "ERROR_CODE_WORKSPACE_ARCHIVE_INVALID", "invalid ZIP directory upload"
	}
	if len(reader.File) > 20 {
		return nil, "ERROR_CODE_WORKSPACE_ARCHIVE_TOO_MANY_ENTRIES", "ZIP has too many entries"
	}
	// Stage every entry first. Any bad trailing entry must leave the live tree
	// byte-for-byte untouched, just as the Host's atomic archive operation does.
	stagedEntries, stagedText, stagedBytes := cloneEntries(ws.entries), cloneText(ws.text), cloneBytes(ws.bytes)
	staged := &workspaceFixture{entries: stagedEntries, text: stagedText, bytes: stagedBytes, access: ws.access}
	removeWorkspaceSubtree(staged, destination)
	var expanded uint64
	for _, file := range reader.File {
		name := strings.TrimSuffix(file.Name, "/")
		if name == "" {
			continue
		}
		if strings.HasPrefix(name, "/") || strings.Contains(name, "..") {
			return nil, "ERROR_CODE_WORKSPACE_ARCHIVE_INVALID", "ZIP entry path is invalid"
		}
		data, err := readZipFile(file)
		if err != nil {
			return nil, "ERROR_CODE_WORKSPACE_ARCHIVE_INVALID", err.Error()
		}
		expanded += uint64(len(data))
		if expanded > 131072 {
			return nil, "ERROR_CODE_WORKSPACE_ARCHIVE_EXPANDED_TOO_LARGE", "ZIP expands beyond fixture limit"
		}
		full := strings.TrimSuffix(destination, "/") + "/" + name
		ensureWorkspaceDirectories(staged, full)
		staged.entries[full] = workspaceEntry(full, filepath.Base(full), "WORKSPACE_ENTRY_KIND_REGULAR_FILE", uint64(len(data)), fmt.Sprintf("rev-zip-%d", uint64Value(ws.access["generation"])+1), utf8.Valid(data), utf8.Valid(data))
		staged.bytes[full] = append([]byte(nil), data...)
		if utf8.Valid(data) {
			staged.text[full] = string(data)
		} else {
			delete(staged.text, full)
		}
	}
	ensureWorkspaceDirectories(staged, destination+"/placeholder")
	entry := staged.entries[strings.TrimSuffix(destination, "/")]
	ws.entries, ws.text, ws.bytes = staged.entries, staged.text, staged.bytes
	advanceWorkspace(ws)
	return cloneMap(entry), "", ""
}

// Uploads have intentionally different semantics from text writes in v1.1.2:
// they are create-or-complete-replace under a quiescence token, with no CAS
// condition or revision fields accepted on the wire.
func checkWorkspaceUploadTarget(ws *workspaceFixture, path, token, expectedKind string) (string, string) {
	if ws == nil {
		return "ERROR_CODE_CODEX_NOT_FOUND", "workspace not found"
	}
	if ws.access["mutationStatus"] != "WORKSPACE_MUTATION_STATUS_ALLOWED" {
		return "ERROR_CODE_WORKSPACE_BUSY", "workspace mutation is busy"
	}
	if token == "" || token != ws.access["quiescenceToken"] {
		return "ERROR_CODE_WORKSPACE_BUSY", "stale workspace quiescence token"
	}
	if strings.Contains(path, "..") || strings.HasPrefix(path, "/") || path == "" {
		return "ERROR_CODE_WORKSPACE_PATH_INVALID", "path must be workspace-relative"
	}
	parent := filepath.ToSlash(filepath.Dir(path))
	if parent != "." {
		entry := ws.entries[parent]
		if entry == nil {
			return "ERROR_CODE_WORKSPACE_ENTRY_NOT_FOUND", "workspace parent directory does not exist"
		}
		if entry["kind"] != "WORKSPACE_ENTRY_KIND_DIRECTORY" {
			return "ERROR_CODE_WORKSPACE_ENTRY_TYPE_UNSUPPORTED", "workspace parent is not a directory"
		}
	}
	if entry := ws.entries[path]; entry != nil && entry["kind"] != expectedKind {
		if entry["kind"] == "WORKSPACE_ENTRY_KIND_SYMBOLIC_LINK" || entry["kind"] == "WORKSPACE_ENTRY_KIND_OTHER" {
			return "ERROR_CODE_WORKSPACE_ENTRY_TYPE_UNSUPPORTED", "workspace target type is unsupported"
		}
		return "ERROR_CODE_CONFLICT", "workspace target kind does not match upload kind"
	}
	return "", ""
}

func checkWorkspaceMutation(ws *workspaceFixture, path, revision, token, condition, expectedKind string) (string, string) {
	if ws == nil {
		return "ERROR_CODE_CODEX_NOT_FOUND", "workspace not found"
	}
	if ws.access["mutationStatus"] != "WORKSPACE_MUTATION_STATUS_ALLOWED" {
		return "ERROR_CODE_WORKSPACE_BUSY", "workspace mutation is busy"
	}
	if token == "" || token != ws.access["quiescenceToken"] {
		return "ERROR_CODE_WORKSPACE_BUSY", "stale workspace quiescence token"
	}
	if strings.Contains(path, "..") || strings.HasPrefix(path, "/") {
		return "ERROR_CODE_WORKSPACE_PATH_INVALID", "path must be workspace-relative"
	}
	parent := filepath.ToSlash(filepath.Dir(path))
	if parent != "." {
		if entry := ws.entries[parent]; entry == nil || entry["kind"] != "WORKSPACE_ENTRY_KIND_DIRECTORY" {
			return "ERROR_CODE_WORKSPACE_ENTRY_NOT_FOUND", "workspace parent directory does not exist"
		}
	}
	existing := ws.entries[path]
	if existing != nil && existing["kind"] != expectedKind {
		return "ERROR_CODE_CONFLICT", "workspace target kind does not match upload kind"
	}
	switch condition {
	case "WORKSPACE_WRITE_CONDITION_CREATE_ONLY":
		if revision != "" {
			return "ERROR_CODE_WORKSPACE_REVISION_CONFLICT", "create-only requires an empty revision"
		}
		if existing != nil {
			return "ERROR_CODE_WORKSPACE_REVISION_CONFLICT", "create target already exists"
		}
	case "WORKSPACE_WRITE_CONDITION_REPLACE_ONLY":
		if existing == nil {
			return "ERROR_CODE_WORKSPACE_ENTRY_NOT_FOUND", "replace target does not exist"
		}
		if revision == "" || revision != text(existing["revision"], "") {
			return "ERROR_CODE_WORKSPACE_REVISION_CONFLICT", "stale workspace revision"
		}
	case "WORKSPACE_WRITE_CONDITION_UPSERT":
		if existing == nil {
			if revision != "" {
				return "ERROR_CODE_WORKSPACE_REVISION_CONFLICT", "target is absent"
			}
		} else if revision == "" || revision != text(existing["revision"], "") {
			return "ERROR_CODE_WORKSPACE_REVISION_CONFLICT", "stale workspace revision"
		}
	default:
		return "ERROR_CODE_INVALID_REQUEST", "unknown workspace write condition"
	}
	return "", ""
}

func removeWorkspaceSubtree(ws *workspaceFixture, root string) {
	prefix := strings.TrimSuffix(root, "/") + "/"
	for path := range ws.entries {
		if path == root || strings.HasPrefix(path, prefix) {
			delete(ws.entries, path)
			delete(ws.text, path)
			delete(ws.bytes, path)
		}
	}
}

func cloneEntries(source map[string]map[string]any) map[string]map[string]any {
	out := map[string]map[string]any{}
	for path, entry := range source {
		out[path] = cloneMap(entry)
	}
	return out
}
func cloneText(source map[string]string) map[string]string {
	out := map[string]string{}
	for path, body := range source {
		out[path] = body
	}
	return out
}
func cloneBytes(source map[string][]byte) map[string][]byte {
	out := map[string][]byte{}
	for path, body := range source {
		out[path] = append([]byte(nil), body...)
	}
	return out
}

func readZipFile(file *zip.File) ([]byte, error) {
	r, err := file.Open()
	if err != nil {
		return nil, err
	}
	defer r.Close()
	var buffer bytes.Buffer
	if _, err := buffer.ReadFrom(r); err != nil {
		return nil, err
	}
	return buffer.Bytes(), nil
}

func ensureWorkspaceDirectories(ws *workspaceFixture, path string) {
	parts := strings.Split(filepath.ToSlash(path), "/")
	for index := 1; index < len(parts); index++ {
		dir := strings.Join(parts[:index], "/")
		if _, ok := ws.entries[dir]; !ok {
			ws.entries[dir] = workspaceEntry(dir, filepath.Base(dir), "WORKSPACE_ENTRY_KIND_DIRECTORY", 0, fmt.Sprintf("rev-dir-%d", uint64Value(ws.access["generation"])+1), false, false)
		}
	}
}

func downloadWorkspace(ws *workspaceFixture, path string) (map[string]any, string, string, []byte, string, string) {
	if ws == nil {
		return nil, "", "", nil, "ERROR_CODE_CODEX_NOT_FOUND", "workspace not found"
	}
	entry := ws.entries[path]
	if entry == nil {
		return nil, "", "", nil, "ERROR_CODE_WORKSPACE_ENTRY_NOT_FOUND", "workspace entry not found: " + path
	}
	if entry["kind"] != "WORKSPACE_ENTRY_KIND_DIRECTORY" {
		return cloneMap(entry), "WORKSPACE_DOWNLOAD_KIND_REGULAR_FILE", filepath.Base(path), append([]byte(nil), ws.bytes[path]...), "", ""
	}
	var buffer bytes.Buffer
	writer := zip.NewWriter(&buffer)
	prefix := strings.TrimSuffix(path, "/") + "/"
	for candidate, content := range ws.bytes {
		if strings.HasPrefix(candidate, prefix) {
			header, err := writer.Create(strings.TrimPrefix(candidate, prefix))
			if err != nil {
				return nil, "", "", nil, "ERROR_CODE_INTERNAL_ERROR", err.Error()
			}
			if _, err := header.Write(content); err != nil {
				return nil, "", "", nil, "ERROR_CODE_INTERNAL_ERROR", err.Error()
			}
		}
	}
	if err := writer.Close(); err != nil {
		return nil, "", "", nil, "ERROR_CODE_INTERNAL_ERROR", err.Error()
	}
	if buffer.Len() > 32768 {
		return nil, "", "", nil, "ERROR_CODE_WORKSPACE_DOWNLOAD_TOO_LARGE", "directory ZIP exceeds fixture limit"
	}
	return cloneMap(entry), "WORKSPACE_DOWNLOAD_KIND_ZIP_DIRECTORY", filepath.Base(path) + ".zip", buffer.Bytes(), "", ""
}

func advanceWorkspace(ws *workspaceFixture) {
	ws.access["generation"] = fmt.Sprint(uint64Value(ws.access["generation"]) + 1)
	ws.access["quiescenceToken"] = fmt.Sprintf("q-%d", uint64Value(ws.access["generation"]))
	ws.access["observedAtUnixMs"] = ms()
}

func (f *fixture) emitWorkspaceState(connectionID int, id string) {
	f.mu.Lock()
	access := workspaceAccess(f.workspaces[id])
	f.mu.Unlock()
	if access != nil {
		f.emit(connectionID, id, map[string]any{"workspaceAccessStateUpdated": map[string]any{"accessState": access}}, nil)
	}
}

func requestPrompt(payload map[string]any) string {
	inputs, _ := payload["input"].([]any)
	for _, rawPart := range inputs {
		part, _ := rawPart.(map[string]any)
		textPart, _ := part["text"].(map[string]any)
		if prompt := text(textPart["text"], ""); prompt != "" {
			return prompt
		}
	}
	return ""
}

func unmaterializedHistoryError(threadID string) string {
	return "app-server RPC error -32600: thread " + threadID + " is not materialized yet; includeTurns is unavailable before first user message"
}

func containsToken(values []string, want string) bool {
	for _, value := range values {
		for _, token := range strings.Split(value, ",") {
			if strings.TrimSpace(token) == want {
				return true
			}
		}
	}
	return false
}

func requestType(req map[string]json.RawMessage) string {
	known := []string{"getHost", "listDirectories", "listSessionCandidates", "listCodexes", "createCodex", "importSession", "watchCodex", "unwatchCodex", "listHistory", "startTurn", "interruptTurn", "respondApproval", "respondUserInput", "unmanageCodex", "renameCodex", "forgetCodex", "getWorkspace", "listWorkspaceEntries", "readWorkspaceTextFile", "writeWorkspaceTextFile", "uploadWorkspaceEntry", "downloadWorkspaceEntry"}
	for _, key := range known {
		if req[key] != nil {
			return key
		}
	}
	return "unknown"
}

func cloneMap(value map[string]any) map[string]any {
	raw, _ := json.Marshal(value)
	var out map[string]any
	_ = json.Unmarshal(raw, &out)
	return out
}
func writeJSON(w http.ResponseWriter, value any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(value)
}
