// fake_host is a deterministic, protocol-level Codex Remote Host fixture.
// It deliberately imports no client internals. Black-box tests launch it as a
// separate process and exercise the built Linux client over WebSocket.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"
)

const subprotocol = "codex-remote.v1.protojson"

type fixture struct {
	mu          sync.Mutex
	mode        string
	hostRunID   string
	nextConn    int
	connections map[int]*peer
	seen        map[string][]byte
	lastRequest map[string]json.RawMessage
	events      []map[string]any
	pongs       int
}

type peer struct {
	conn *websocket.Conn
	mu   sync.Mutex
}

func (p *peer) write(value any) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	return writeJSON(p.conn, value)
}

func main() {
	listen := flag.String("listen", "127.0.0.1:0", "loopback listen address")
	addressFile := flag.String("address-file", "", "write ws URL here once listening")
	mode := flag.String("mode", "normal", "deterministic protocol scenario")
	flag.Parse()

	ln, err := net.Listen("tcp", *listen)
	if err != nil {
		log.Fatal(err)
	}
	f := newFixture(*mode)
	mux := http.NewServeMux()
	mux.HandleFunc("/connect", f.connect)
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("ok\n")) })
	mux.HandleFunc("/admin/stats", f.stats)
	mux.HandleFunc("/admin/reset", f.reset)
	mux.HandleFunc("/admin/disconnect", f.disconnect)
	mux.HandleFunc("/admin/restart", f.restart)
	mux.HandleFunc("/admin/emit", f.emitLive)
	mux.HandleFunc("/admin/emit-large", f.emitLarge)

	url := "ws://" + ln.Addr().String() + "/connect"
	if *addressFile != "" {
		if err := os.WriteFile(*addressFile, []byte(url+"\n"), 0o600); err != nil {
			log.Fatal(err)
		}
	}
	log.Printf("LISTEN_URL=%s", url)
	if err := (&http.Server{Handler: mux}).Serve(ln); err != nil && err != http.ErrServerClosed {
		log.Fatal(err)
	}
}

func newFixture(mode string) *fixture {
	f := &fixture{
		mode: mode, hostRunID: "fake-host-run-1", connections: make(map[int]*peer), seen: make(map[string][]byte), lastRequest: make(map[string]json.RawMessage),
	}
	f.events = canonicalEvents()
	if mode == "manual-resume" {
		f.events = append(f.events, partialEvent(10))
	}
	if mode == "pending-resolved" {
		f.events = append(f.events, resolvedPendingEvents()...)
	}
	return f
}

func (f *fixture) connect(w http.ResponseWriter, r *http.Request) {
	options := &websocket.AcceptOptions{Subprotocols: []string{subprotocol}}
	if f.mode == "no-subprotocol" {
		options = nil
	}
	c, err := websocket.Accept(w, r, options)
	if err != nil {
		return
	}
	if f.mode != "no-subprotocol" && c.Subprotocol() != subprotocol {
		_ = c.Close(websocket.StatusPolicyViolation, "required subprotocol")
		return
	}
	p := &peer{conn: c}
	f.mu.Lock()
	f.nextConn++
	id := f.nextConn
	f.connections[id] = p
	f.mu.Unlock()
	defer func() {
		f.mu.Lock()
		delete(f.connections, id)
		f.mu.Unlock()
		c.CloseNow()
	}()

	typ, raw, err := c.Read(r.Context())
	if err != nil || typ != websocket.MessageText {
		return
	}
	var first map[string]json.RawMessage
	if json.Unmarshal(raw, &first) != nil || first["clientHello"] == nil {
		_ = p.write(closeFrame("CLOSE_CODE_HELLO_REQUIRED", "ClientHello required", false))
		_ = c.Close(websocket.StatusPolicyViolation, "ClientHello required")
		return
	}
	var clientHello struct {
		ProtocolVersion struct {
			Major uint32 `json:"major"`
			Minor uint32 `json:"minor"`
			Patch uint32 `json:"patch"`
		} `json:"protocolVersion"`
	}
	if json.Unmarshal(first["clientHello"], &clientHello) != nil || clientHello.ProtocolVersion.Major != 1 || clientHello.ProtocolVersion.Minor != 1 || clientHello.ProtocolVersion.Patch != 2 {
		_ = p.write(closeFrame("CLOSE_CODE_PROTOCOL_VERSION_UNSUPPORTED", "Host protocol must be exactly 1.1.2", false))
		_ = c.Close(websocket.StatusPolicyViolation, "Host protocol must be exactly 1.1.2")
		return
	}
	if f.mode == "invalid-frame" {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = c.Write(ctx, websocket.MessageText, []byte("{"))
		return
	}
	if f.mode == "binary-frame" {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = c.Write(ctx, websocket.MessageBinary, []byte{0, 1, 2})
		return
	}
	f.mu.Lock()
	runID := f.hostRunID
	f.mu.Unlock()
	hello := serverHello(id, runID)
	if f.mode == "incomplete-hello" {
		delete(hello["serverHello"].(map[string]any), "hostRunId")
	}
	if err := p.write(hello); err != nil {
		return
	}
	if f.mode == "unknown-response" {
		_ = p.write(response("unknown-response-id", "getHost", map[string]any{"host": hostInfo(), "capabilities": capabilities()}))
	}
	// A protocol Ping validates that clients answer heartbeats while idle.
	_ = p.write(map[string]any{"ping": map[string]any{"nonce": "9001", "sentAtUnixMs": ms()}})

	for {
		typ, raw, err = c.Read(context.Background())
		if err != nil {
			return
		}
		if typ != websocket.MessageText {
			_ = p.write(closeFrame("CLOSE_CODE_INVALID_FRAME", "text frames required", false))
			_ = c.Close(websocket.StatusUnsupportedData, "text frames required")
			return
		}
		var frame map[string]json.RawMessage
		if json.Unmarshal(raw, &frame) != nil {
			_ = p.write(closeFrame("CLOSE_CODE_INVALID_FRAME", "invalid ProtoJSON", false))
			return
		}
		if frame["pong"] != nil {
			f.mu.Lock()
			f.pongs++
			f.mu.Unlock()
			continue
		}
		if frame["request"] == nil {
			continue
		}
		go f.handleRequest(p, frame["request"])
	}
}

func (f *fixture) handleRequest(p *peer, raw json.RawMessage) {
	var req map[string]json.RawMessage
	if err := json.Unmarshal(raw, &req); err != nil {
		return
	}
	var id string
	_ = json.Unmarshal(req["requestId"], &id)
	if id == "" {
		return
	}
	fingerprintMap := make(map[string]json.RawMessage, len(req))
	for key, value := range req {
		if key != "requestId" && key != "sentAtUnixMs" && key != "deadlineUnixMs" {
			fingerprintMap[key] = value
		}
	}
	fingerprint, _ := json.Marshal(fingerprintMap)
	f.mu.Lock()
	old, duplicate := f.seen[id]
	if !duplicate {
		f.seen[id] = fingerprint
	}
	f.mu.Unlock()
	if duplicate && string(old) != string(fingerprint) {
		_ = p.write(response(id, "error", map[string]any{"code": "ERROR_CODE_CONFLICT", "message": "request_id reused with a different payload"}))
		return
	}

	typeName := requestType(req)
	f.mu.Lock()
	f.lastRequest[typeName] = append(json.RawMessage(nil), req[typeName]...)
	f.mu.Unlock()
	if id == "slow-request" {
		time.Sleep(150 * time.Millisecond)
	}
	if id == "late-request" {
		time.Sleep(350 * time.Millisecond)
	}
	if id == "blocked-request" {
		time.Sleep(5 * time.Second)
	}
	if f.mode == "disconnect-request" {
		_ = p.conn.Close(websocket.StatusInternalError, "fixture disconnect before response")
		return
	}
	var payload any
	switch typeName {
	case "getHost":
		payload = map[string]any{"host": hostInfo(), "capabilities": capabilities()}
	case "listDirectories":
		payload = map[string]any{"parentPath": "/work", "directories": []any{map[string]any{"name": "demo", "path": "/work/demo"}}, "page": map[string]any{}}
	case "listSessionCandidates":
		payload = map[string]any{"normalizedCwd": "/work/demo", "sessions": []any{map[string]any{"sessionId": "session-1", "cwd": "/work/demo", "title": "Existing session", "preview": "resume me", "source": "rollout", "createdAtUnixMs": ms(), "updatedAtUnixMs": ms(), "availability": "SESSION_AVAILABILITY_RESUMABLE", "completeness": map[string]any{}}}, "page": map[string]any{}}
	case "listCodexes":
		payload = map[string]any{"codexes": []any{codex()}, "page": map[string]any{}}
	case "createCodex":
		payload = map[string]any{"codex": codex(), "directoryCreated": true, "deduplicated": duplicate}
	case "importSession":
		payload = map[string]any{"codex": codex(), "alreadyManaged": false, "historyComplete": true, "deduplicated": duplicate}
	case "watchCodex":
		f.handleWatch(p, id, req[typeName])
		return
	case "unwatchCodex":
		payload = map[string]any{"codexId": "codex-1"}
	case "listHistory":
		payload = map[string]any{"history": map[string]any{"codexId": "codex-1", "turns": []any{completedTurn()}, "page": map[string]any{}, "historyComplete": true, "completeness": map[string]any{}}}
	case "startTurn":
		payload = map[string]any{"turnId": "turn-live", "deduplicated": duplicate}
	case "interruptTurn":
		payload = map[string]any{"turnId": "turn-live", "deduplicated": duplicate}
	case "respondApproval":
		payload = map[string]any{"approval": approval("APPROVAL_STATUS_ALLOWED"), "deduplicated": duplicate}
	case "respondUserInput":
		payload = map[string]any{"request": userInput(true), "deduplicated": duplicate}
	case "unmanageCodex":
		payload = map[string]any{"codex": unmanagedCodex(), "deduplicated": duplicate}
	case "renameCodex":
		var rename struct {
			CodexID string `json:"codexId"`
			Title   string `json:"title"`
		}
		_ = json.Unmarshal(req[typeName], &rename)
		updated := codex()
		updated["codexId"] = rename.CodexID
		updated["title"] = rename.Title
		payload = map[string]any{"codex": updated, "deduplicated": duplicate}
	case "forgetCodex":
		var forget struct {
			CodexID string `json:"codexId"`
		}
		_ = json.Unmarshal(req[typeName], &forget)
		payload = map[string]any{"codexId": forget.CodexID, "deduplicated": duplicate}
	case "getWorkspace":
		payload = map[string]any{"codexId": "codex-1", "workspaceRoot": "/work/demo", "accessState": workspaceAccess()}
	case "listWorkspaceEntries":
		payload = map[string]any{"codexId": "codex-1", "relativeDirectory": "", "entries": []any{workspaceEntry("README.md", "README.md", 20, "rev-readme-1"), workspaceDirectory("src", "rev-src-1")}, "page": map[string]any{}}
	case "readWorkspaceTextFile":
		payload = map[string]any{"entry": workspaceEntry("README.md", "README.md", 20, "rev-readme-1"), "utf8Text": "# Fixture workspace\n"}
	case "writeWorkspaceTextFile":
		payload = map[string]any{"entry": workspaceEntry("notes.txt", "notes.txt", 5, "rev-notes-2"), "deduplicated": duplicate}
	case "uploadWorkspaceEntry":
		payload = map[string]any{"entry": workspaceEntry("upload.txt", "upload.txt", 4, "rev-upload-2"), "deduplicated": duplicate}
	case "downloadWorkspaceEntry":
		// Deliberately non-text bytes: the real CLI --output-file path must not
		// accidentally stringify or base64-write a download response.
		payload = map[string]any{"entry": workspaceEntry("README.md", "README.md", 4, "rev-readme-1"), "kind": "WORKSPACE_DOWNLOAD_KIND_REGULAR_FILE", "filename": "README.bin", "content": "AP+AQQ=="}
	default:
		_ = p.write(response(id, "error", map[string]any{"code": "ERROR_CODE_INVALID_REQUEST", "message": "unsupported request", "retryable": false}))
		return
	}
	wireResponse := response(id, typeName, payload)
	_ = p.write(wireResponse)
	if f.mode == "duplicate-response" {
		_ = p.write(wireResponse)
	}
}

func (f *fixture) handleWatch(p *peer, id string, raw json.RawMessage) {
	var watch struct {
		CodexID       string  `json:"codexId"`
		AfterEventSeq *string `json:"afterEventSeq"`
		AfterHostRun  string  `json:"afterHostRunId"`
	}
	_ = json.Unmarshal(raw, &watch)
	f.mu.Lock()
	runID := f.hostRunID
	events := append([]map[string]any(nil), f.events...)
	f.mu.Unlock()
	start := 0
	mode := "WATCH_MODE_RESET"
	reason := "WATCH_RESET_REASON_INITIAL_WATCH"
	result := map[string]any{"codexId": "codex-1", "mode": mode, "headEventSeq": "0", "replayFromEventSeq": "0", "resetReason": reason, "resetView": currentView()}
	if watch.AfterEventSeq != nil && watch.AfterHostRun == runID {
		fmt.Sscan(*watch.AfterEventSeq, &start)
		result = map[string]any{"codexId": "codex-1", "mode": "WATCH_MODE_RESUMED", "headEventSeq": fmt.Sprint(len(events)), "replayFromEventSeq": fmt.Sprint(start + 1)}
	} else if watch.AfterEventSeq != nil {
		result["resetReason"] = "WATCH_RESET_REASON_HOST_RESTARTED"
		result["headEventSeq"] = fmt.Sprint(len(events))
		result["resetView"] = finalView()
		start = len(events)
	}
	if f.mode == "reset-head-mismatch" {
		result["mode"] = "WATCH_MODE_RESET"
		result["headEventSeq"] = "9"
		result["resetView"] = currentView()
		start = len(events)
	}
	if f.mode == "resumed-invalid-range" {
		result = map[string]any{"codexId": watch.CodexID, "mode": "WATCH_MODE_RESUMED", "headEventSeq": "9", "replayFromEventSeq": "11"}
		start = len(events)
	}
	if watch.CodexID != "" && watch.CodexID != "codex-1" {
		result["codexId"] = watch.CodexID
		if view, ok := result["resetView"].(map[string]any); ok {
			if info, ok := view["codex"].(map[string]any); ok {
				info["codexId"] = watch.CodexID
			}
		}
		for i := range events {
			events[i] = cloneMap(events[i])
			events[i]["codexId"] = watch.CodexID
		}
	}
	_ = p.write(response(id, "watchCodex", result))
	for i := start; i < len(events); i++ {
		_ = p.write(map[string]any{"event": events[i]})
	}
}

func (f *fixture) stats(w http.ResponseWriter, _ *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	_ = json.NewEncoder(w).Encode(map[string]any{"hostRunId": f.hostRunID, "connections": len(f.connections), "connectionAttempts": f.nextConn, "pongs": f.pongs, "requestIds": sortedKeys(f.seen), "lastRequest": f.lastRequest})
}

func (f *fixture) reset(w http.ResponseWriter, _ *http.Request) {
	f.mu.Lock()
	f.hostRunID = "fake-host-run-1"
	f.seen = make(map[string][]byte)
	f.lastRequest = make(map[string]json.RawMessage)
	f.events = canonicalEvents()
	f.pongs = 0
	f.nextConn = 0
	f.mu.Unlock()
	w.WriteHeader(http.StatusNoContent)
}

func (f *fixture) disconnect(w http.ResponseWriter, _ *http.Request) {
	f.closeConnections("deterministic disconnect")
	w.WriteHeader(http.StatusNoContent)
}

func (f *fixture) restart(w http.ResponseWriter, _ *http.Request) {
	f.mu.Lock()
	f.hostRunID = fmt.Sprintf("fake-host-run-%d", time.Now().UnixNano())
	f.mu.Unlock()
	f.closeConnections("deterministic host restart")
	w.WriteHeader(http.StatusNoContent)
}

func (f *fixture) emitLive(w http.ResponseWriter, _ *http.Request) {
	f.publish(w, func(seq int) map[string]any {
		return map[string]any{"codexId": "codex-1", "eventSeq": fmt.Sprint(seq), "occurredAtUnixMs": ms(), "warningRaised": map[string]any{"warning": map[string]any{"code": "WARNING_CODE_RUNTIME_RESTARTED", "message": "live admin event"}}}
	})
}

func (f *fixture) emitLarge(w http.ResponseWriter, _ *http.Request) {
	f.publish(w, func(seq int) map[string]any {
		text := strings.Repeat("bounded-output-", 18000)
		return map[string]any{
			"codexId": "codex-1", "eventSeq": fmt.Sprint(seq), "occurredAtUnixMs": ms(),
			"completeness":  map[string]any{"truncated": true, "originalSizeBytes": "999999", "reason": "fixture frame budget"},
			"itemCompleted": map[string]any{"item": map[string]any{"itemId": "large-agent", "turnId": "turn-live", "status": "ITEM_STATUS_COMPLETED", "agentMessage": map[string]any{"text": text}, "completeness": map[string]any{"truncated": true, "originalSizeBytes": "999999", "reason": "fixture frame budget"}}},
		}
	})
}

func (f *fixture) publish(w http.ResponseWriter, build func(seq int) map[string]any) {
	f.mu.Lock()
	seq := len(f.events) + 1
	event := build(seq)
	f.events = append(f.events, event)
	connections := make([]*peer, 0, len(f.connections))
	for _, p := range f.connections {
		connections = append(connections, p)
	}
	f.mu.Unlock()
	for _, p := range connections {
		_ = p.write(map[string]any{"event": event})
	}
	w.WriteHeader(http.StatusNoContent)
}

func (f *fixture) closeConnections(reason string) {
	f.mu.Lock()
	connections := make([]*peer, 0, len(f.connections))
	for _, p := range f.connections {
		connections = append(connections, p)
	}
	f.mu.Unlock()
	for _, p := range connections {
		_ = p.conn.Close(websocket.StatusServiceRestart, reason)
	}
}

func writeJSON(c *websocket.Conn, value any) error {
	raw, err := json.Marshal(value)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	return c.Write(ctx, websocket.MessageText, raw)
}

func response(id, kind string, payload any) map[string]any {
	return map[string]any{"response": map[string]any{"requestId": id, "respondedAtUnixMs": ms(), kind: payload}}
}

func requestType(req map[string]json.RawMessage) string {
	keys := make([]string, 0, len(req))
	for key := range req {
		if key != "requestId" && key != "sentAtUnixMs" && key != "deadlineUnixMs" {
			keys = append(keys, key)
		}
	}
	sort.Strings(keys)
	if len(keys) == 0 {
		return ""
	}
	return keys[0]
}

func serverHello(id int, runID string) map[string]any {
	return map[string]any{"serverHello": map[string]any{
		"connectionId": fmt.Sprintf("fake-connection-%d", id), "hostId": "fake-host", "hostRunId": runID,
		"protocolVersion": map[string]any{"major": 1, "minor": 1, "patch": 2}, "hostVersion": "fake/1.1.2", "hostStatus": "HOST_STATUS_READY",
		"runtime":      map[string]any{"status": "RUNTIME_STATUS_READY", "codexVersion": "fake", "appServerVersion": "fake", "startedAtUnixMs": ms()},
		"capabilities": capabilities(), "heartbeatIntervalMs": "250", "connectionTimeoutMs": "3000", "maxFrameBytes": "4194304",
	}}
}

func closeFrame(code, message string, reconnect bool) map[string]any {
	return map[string]any{"close": map[string]any{"code": code, "message": message, "reconnectAllowed": reconnect}}
}

func hostInfo() map[string]any {
	return map[string]any{"hostId": "fake-host", "name": "Fixture Host", "status": "HOST_STATUS_READY", "hostVersion": "fake/1.1.2", "runtime": map[string]any{"status": "RUNTIME_STATUS_READY", "codexVersion": "fake", "appServerVersion": "fake"}, "startedAtUnixMs": ms()}
}

func capabilities() map[string]any {
	return map[string]any{"featureIds": []string{"watch", "approval", "user-input", "management-lease", "workspace"}, "models": []string{"gpt-test"}, "modes": []string{"default", "plan"}, "approvalPolicies": []string{"on-request"}, "sessionSourceKinds": []string{"rollout"}, "maxWatchesPerConnection": 8, "maxPageSize": 100, "workspace": map[string]any{"maxTextFileBytes": "65536", "maxInlineUploadBytes": "32768", "maxInlineDownloadBytes": "32768", "maxArchiveExpandedBytes": "131072", "maxArchiveEntryCount": 20}}
}

func codex() map[string]any {
	return map[string]any{"codexId": "codex-1", "threadId": "thread-1", "cwd": "/work/demo", "title": "Demo Codex", "origin": "CODEX_ORIGIN_REMOTE_CREATED", "status": "CODEX_STATUS_RUNNING", "activeTurnId": "turn-live", "createdAtUnixMs": ms(), "lastActivityAtUnixMs": ms(), "managementState": "MANAGEMENT_STATE_MANAGED", "managedUntilUnixMs": fmt.Sprint(time.Now().Add(120 * time.Minute).UnixMilli())}
}

func unmanagedCodex() map[string]any {
	c := codex()
	c["status"] = "CODEX_STATUS_IDLE"
	c["activeTurnId"] = ""
	c["managementState"] = "MANAGEMENT_STATE_UNMANAGED"
	c["managedUntilUnixMs"] = "0"
	return c
}
func workspaceAccess() map[string]any {
	return map[string]any{"mutationStatus": "WORKSPACE_MUTATION_STATUS_ALLOWED", "activeAgentCount": 0, "quiescenceToken": "q-1", "observedAtUnixMs": ms(), "generation": "1"}
}
func workspaceEntry(path, name string, size uint64, revision string) map[string]any {
	return map[string]any{"relativePath": path, "name": name, "kind": "WORKSPACE_ENTRY_KIND_REGULAR_FILE", "sizeBytes": fmt.Sprint(size), "modifiedAtUnixMs": ms(), "revision": revision, "textViewable": true, "textEditable": true}
}
func workspaceDirectory(path, revision string) map[string]any {
	return map[string]any{"relativePath": path, "name": path, "kind": "WORKSPACE_ENTRY_KIND_DIRECTORY", "sizeBytes": "0", "modifiedAtUnixMs": ms(), "revision": revision}
}

func currentView() map[string]any {
	return map[string]any{"codex": codex(), "activeTurn": map[string]any{"turnId": "turn-live", "status": "TURN_STATUS_RUNNING", "startedAtUnixMs": ms(), "completeness": map[string]any{}}, "headEventSeq": "0", "generatedAtUnixMs": ms(), "completeness": map[string]any{}}
}

func finalView() map[string]any {
	v := currentView()
	v["headEventSeq"] = fmt.Sprint(len(canonicalEvents()))
	v["pendingRequests"] = []any{map[string]any{"approval": approval("APPROVAL_STATUS_PENDING")}, map[string]any{"userInput": userInput(false)}}
	v["completeness"] = map[string]any{"incomplete": true, "reason": "host-restart-reset"}
	return v
}

func completedTurn() map[string]any {
	return map[string]any{"turnId": "turn-history", "status": "TURN_STATUS_COMPLETED", "startedAtUnixMs": ms(), "completedAtUnixMs": ms(), "items": []any{map[string]any{"itemId": "history-agent", "turnId": "turn-history", "status": "ITEM_STATUS_COMPLETED", "agentMessage": map[string]any{"text": "historical answer"}, "completeness": map[string]any{}}}, "completeness": map[string]any{}, "provenance": "PROVENANCE_KIND_IMPORTED_HISTORY"}
}

func approval(status string) map[string]any {
	a := map[string]any{"approvalId": "approval-1", "turnId": "turn-live", "itemId": "command-1", "kind": "command", "status": status, "title": "Run command?", "explanation": "fixture approval", "command": []string{"printf", "ok"}, "allowedDecisions": []string{"APPROVAL_DECISION_ALLOW", "APPROVAL_DECISION_DENY"}, "createdAtUnixMs": ms()}
	if status != "APPROVAL_STATUS_PENDING" {
		a["resolvedAtUnixMs"] = ms()
		a["resolvedDecision"] = "APPROVAL_DECISION_ALLOW"
		if status == "APPROVAL_STATUS_DENIED" {
			a["resolvedDecision"] = "APPROVAL_DECISION_DENY"
		}
	}
	return a
}

func userInput(resolved bool) map[string]any {
	u := map[string]any{"userInputRequestId": "input-1", "turnId": "turn-live", "itemId": "tool-1", "resolved": resolved, "createdAtUnixMs": ms(), "questions": []any{map[string]any{"questionId": "choice", "header": "Choice", "prompt": "Choose one", "options": []any{map[string]any{"optionId": "a", "label": "A", "description": "first"}, map[string]any{"optionId": "b", "label": "B", "description": "second"}}, "allowsFreeForm": true}}, "completeness": map[string]any{}}
	if resolved {
		u["resolvedAtUnixMs"] = ms()
		u["resolvedAnswers"] = []any{map[string]any{"questionId": "choice", "selectedOptionIds": []string{"a"}}}
	}
	return u
}

func canonicalEvents() []map[string]any {
	base := func(seq int, body map[string]any) map[string]any {
		out := map[string]any{"codexId": "codex-1", "eventSeq": fmt.Sprint(seq), "occurredAtUnixMs": ms(), "causedByRequestId": "watch-seed", "completeness": map[string]any{}}
		for key, value := range body {
			out[key] = value
		}
		return out
	}
	return []map[string]any{
		base(1, map[string]any{"codexUpdated": map[string]any{"codex": codex()}}),
		base(2, map[string]any{"turnUpdated": map[string]any{"turnId": "turn-live", "status": "TURN_STATUS_RUNNING", "startedAtUnixMs": ms()}}),
		base(3, map[string]any{"itemStarted": map[string]any{"item": map[string]any{"itemId": "agent-1", "turnId": "turn-live", "status": "ITEM_STATUS_RUNNING", "agentMessage": map[string]any{}, "completeness": map[string]any{}}}}),
		base(4, map[string]any{"itemDelta": map[string]any{"turnId": "turn-live", "itemId": "agent-1", "chunkSeq": "1", "text": "streamed answer"}}),
		base(5, map[string]any{"itemUpdated": map[string]any{"item": map[string]any{"itemId": "agent-1", "turnId": "turn-live", "status": "ITEM_STATUS_RUNNING", "agentMessage": map[string]any{"text": "streamed answer"}, "completeness": map[string]any{"incomplete": true, "reason": "fixture partial"}}}}),
		base(6, map[string]any{"itemCompleted": map[string]any{"item": map[string]any{"itemId": "agent-1", "turnId": "turn-live", "status": "ITEM_STATUS_COMPLETED", "agentMessage": map[string]any{"text": "streamed answer complete"}, "completeness": map[string]any{}}}}),
		base(7, map[string]any{"pendingRequestUpdated": map[string]any{"request": map[string]any{"approval": approval("APPROVAL_STATUS_PENDING")}}}),
		base(8, map[string]any{"pendingRequestUpdated": map[string]any{"request": map[string]any{"userInput": userInput(false)}}}),
		base(9, map[string]any{"warningRaised": map[string]any{"warning": map[string]any{"code": "WARNING_CODE_HISTORY_IMPORT_INCOMPLETE", "message": "fixture warning", "metadata": map[string]string{"source": "fake"}}}}),
	}
}

func partialEvent(seq int) map[string]any {
	return map[string]any{
		"codexId": "codex-1", "eventSeq": fmt.Sprint(seq), "occurredAtUnixMs": ms(),
		"completeness": map[string]any{"incomplete": true, "reason": "fixture resumed partial"},
		"itemDelta":    map[string]any{"turnId": "turn-live", "itemId": "agent-1", "chunkSeq": "9", "text": " resumed tail"},
	}
}

func resolvedPendingEvents() []map[string]any {
	return []map[string]any{
		{"codexId": "codex-1", "eventSeq": "10", "occurredAtUnixMs": ms(), "pendingRequestUpdated": map[string]any{"request": map[string]any{"approval": approval("APPROVAL_STATUS_DENIED")}}},
		{"codexId": "codex-1", "eventSeq": "11", "occurredAtUnixMs": ms(), "pendingRequestUpdated": map[string]any{"request": map[string]any{"userInput": userInput(true)}}},
	}
}

func cloneMap(input map[string]any) map[string]any {
	raw, _ := json.Marshal(input)
	var output map[string]any
	_ = json.Unmarshal(raw, &output)
	return output
}

func sortedKeys[V any](values map[string]V) []string {
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

func ms() string { return fmt.Sprint(time.Now().UnixMilli()) }
