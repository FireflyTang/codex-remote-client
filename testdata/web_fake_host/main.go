// web_fake_host is an independent browser black-box fixture. It speaks only
// the public WebSocket + ProtoJSON contract and intentionally imports no
// codex-remote client packages.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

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
	mu          sync.Mutex
	hostRun     int
	connection  int
	peers       map[int]*peer
	codexes     map[string]map[string]any
	heads       map[string]uint64
	events      map[string][]map[string]any
	watches     map[int]map[string]bool
	requests    []map[string]any
	watchLog    []map[string]any
	clientHello []map[string]any
	pongs       int
	nextError   string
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
		hostRun: 1, peers: map[int]*peer{}, watches: map[int]map[string]bool{}, heads: map[string]uint64{"codex-alpha": 0, "codex-beta": 0}, events: map[string][]map[string]any{},
		codexes: map[string]map[string]any{
			"codex-alpha": codex("codex-alpha", "Alpha workspace", "/work/alpha", "CODEX_STATUS_IDLE", ms()),
			"codex-beta":  codex("codex-beta", "Beta approvals", "/work/beta", "CODEX_STATUS_WAITING_FOR_APPROVAL", msOffset(-1000)),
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
	f.mu.Lock()
	f.clientHello = append(f.clientHello, cloneMap(first["clientHello"].(map[string]any)))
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
			f.mu.Lock()
			f.pongs++
			f.mu.Unlock()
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
		result = map[string]any{"parentPath": "/work", "directories": []any{map[string]any{"name": "alpha", "path": "/work/alpha"}, map[string]any{"name": "new-project", "path": "/work/new-project"}}, "page": map[string]any{}}
	case "listSessionCandidates":
		result = map[string]any{"normalizedCwd": "/work/import", "sessions": []any{map[string]any{"sessionId": "native-session-7", "cwd": "/work/import", "title": "Recovered native session", "preview": "continue the earlier task", "source": "rollout", "createdAtUnixMs": ms(), "updatedAtUnixMs": ms(), "availability": "SESSION_AVAILABILITY_RESUMABLE", "completeness": map[string]any{}}}, "page": map[string]any{}}
	case "createCodex":
		created := codex("codex-created", text(payload["title"], "Created from browser"), text(payload["cwd"], "/work/new-project"), "CODEX_STATUS_IDLE", ms())
		f.mu.Lock()
		f.codexes["codex-created"] = created
		f.heads["codex-created"] = 0
		f.mu.Unlock()
		result = map[string]any{"codex": cloneMap(created), "directoryCreated": true, "deduplicated": false}
	case "importSession":
		created := codex("codex-imported", "Recovered native session", "/work/import", "CODEX_STATUS_IDLE", ms())
		f.mu.Lock()
		f.codexes["codex-imported"] = created
		f.heads["codex-imported"] = 0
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
		turns := []any{}
		if id == "codex-alpha" {
			turns = append(turns, historyTurn())
		}
		historyIncomplete := id == "codex-alpha" || id == "codex-beta"
		reason := "history page bounded"
		if id == "codex-beta" {
			reason = "fixture history clipped"
		}
		result = map[string]any{"history": map[string]any{"codexId": id, "turns": turns, "page": map[string]any{}, "historyComplete": !historyIncomplete, "completeness": completeness(historyIncomplete, reason)}}
	case "startTurn":
		result = map[string]any{"turnId": "turn-live", "deduplicated": false}
		_ = p.send(response(requestID, operation, result))
		go f.emitLiveSequence(connectionID, text(payload["codexId"], "codex-alpha"), p)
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
	default:
		_ = p.send(response(requestID, "error", map[string]any{"code": "ERROR_CODE_CAPABILITY_NOT_SUPPORTED", "message": "fixture does not implement " + operation}))
		return
	}
	_ = p.send(response(requestID, operation, result))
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
	f.mu.Unlock()
	view := map[string]any{"codex": c, "pendingRequests": []any{}, "headEventSeq": fmt.Sprint(head), "generatedAtUnixMs": ms(), "completeness": completeness(id == "codex-beta", "current view clipped by fixture")}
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
	writeJSON(w, map[string]any{"hostRunId": fmt.Sprintf("web-fake-run-%d", f.hostRun), "connectionsOpened": f.connection, "activeConnections": len(f.peers), "requests": f.requests, "watchLog": f.watchLog, "clientHello": f.clientHello, "pongs": f.pongs})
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
	event := f.appendEventLocked(id, map[string]any{"warningRaised": map[string]any{"warning": map[string]any{"code": "WARNING_CODE_RUNTIME_RESTARTED", "message": message, "metadata": map[string]any{"source": "offline-fixture"}}}}, nil)
	f.mu.Unlock()
	writeJSON(w, event)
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
		withCompleteness(item("agent-1", "turn-history", "ITEM_STATUS_COMPLETED", "agentMessage", map[string]any{"text": "The browser client is ready."}), map[string]any{"incomplete": true, "originalSizeBytes": "2048", "reason": "item history partial"}),
		item("reason-1", "turn-history", "ITEM_STATUS_COMPLETED", "reasoningSummary", map[string]any{"text": "Checked the protocol flow."}),
		item("plan-1", "turn-history", "ITEM_STATUS_COMPLETED", "plan", map[string]any{"steps": []any{map[string]any{"text": "Connect to Host", "status": "completed"}, map[string]any{"text": "Render sessions", "status": "in_progress"}}}),
		item("command-1", "turn-history", "ITEM_STATUS_COMPLETED", "command", map[string]any{"argv": []any{"go", "test", "./..."}, "cwd": "/work/alpha", "output": "ok all packages", "exitCode": 0, "hasExitCode": true}),
		item("tool-1", "turn-history", "ITEM_STATUS_COMPLETED", "tool", map[string]any{"toolName": "read_file", "summary": "Read source", "resultSummary": "42 lines"}),
		item("files-1", "turn-history", "ITEM_STATUS_COMPLETED", "fileChange", map[string]any{"changes": []any{map[string]any{"path": "web/src/App.jsx", "kind": "FILE_CHANGE_KIND_MODIFIED"}}, "unifiedDiff": "@@ -1 +1 @@\n-old\n+new"}),
	}
	return map[string]any{"turnId": "turn-history", "status": "TURN_STATUS_COMPLETED", "startedAtUnixMs": msOffset(-2000), "completedAtUnixMs": msOffset(-1000), "items": items, "completeness": map[string]any{"truncated": true, "originalSizeBytes": "16384", "reason": "turn history clipped"}, "provenance": "PROVENANCE_KIND_IMPORTED_HISTORY"}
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
	return map[string]any{"codexId": id, "threadId": "thread-" + id, "cwd": cwd, "title": title, "origin": "CODEX_ORIGIN_REMOTE_CREATED", "status": status, "createdAtUnixMs": activity, "lastActivityAtUnixMs": activity}
}

func serverHello(connection, run int) map[string]any {
	return map[string]any{"serverHello": map[string]any{"connectionId": fmt.Sprintf("web-conn-%d", connection), "hostId": "web-fake-host", "hostRunId": fmt.Sprintf("web-fake-run-%d", run), "protocolVersion": map[string]any{"major": 1, "minor": 0}, "hostVersion": "fixture-1", "hostStatus": "HOST_STATUS_READY", "runtime": runtimeInfo(), "capabilities": capabilities(), "heartbeatIntervalMs": "1000", "connectionTimeoutMs": "5000", "maxFrameBytes": "1048576"}}
}

func hostInfo() map[string]any {
	return map[string]any{"hostId": "web-fake-host", "name": "Browser Fake Host", "status": "HOST_STATUS_READY", "hostVersion": "fixture-1", "runtime": runtimeInfo(), "startedAtUnixMs": msOffset(-10000)}
}
func runtimeInfo() map[string]any {
	return map[string]any{"status": "RUNTIME_STATUS_READY", "codexVersion": "fixture-codex", "appServerVersion": "fixture-app-server", "startedAtUnixMs": msOffset(-9000), "restartCount": "0"}
}
func capabilities() map[string]any {
	return map[string]any{"featureIds": []any{"watch", "approval", "user-input"}, "models": []any{"fixture-model"}, "modes": []any{"default"}, "approvalPolicies": []any{"on-request"}, "sessionSourceKinds": []any{"rollout"}, "maxWatchesPerConnection": 16, "maxPageSize": 100}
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
	known := []string{"getHost", "listDirectories", "listSessionCandidates", "listCodexes", "createCodex", "importSession", "watchCodex", "unwatchCodex", "listHistory", "startTurn", "interruptTurn", "respondApproval", "respondUserInput"}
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
