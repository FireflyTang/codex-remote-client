package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	remotev1 "github.com/FireflyTang/codex-remote-protocol/gen/go/codex/remote/v1"
	"github.com/coder/websocket"
	"google.golang.org/protobuf/encoding/protojson"
)

func TestFixtureFramesAreValidIDLProtoJSON(t *testing.T) {
	frames := []map[string]any{
		serverHello(1, 1),
		response("history", "listHistory", map[string]any{"history": map[string]any{
			"codexId": "codex-alpha", "turns": []any{historyTurn()}, "page": map[string]any{},
			"historyComplete": false, "completeness": completeness(true, "history page bounded"),
		}}),
		response("approval", "respondApproval", map[string]any{"approval": approvalState("APPROVAL_STATUS_PENDING"), "deduplicated": false}),
		response("materialized", "listHistory", map[string]any{"history": map[string]any{"codexId": "codex-created", "turns": []any{materializedTurn("first")}, "page": map[string]any{}, "historyComplete": true, "completeness": map[string]any{}}}),
		response("handoff", "listHistory", map[string]any{"history": map[string]any{"codexId": "codex-alpha", "turns": []any{historyHandoffTurn()}, "page": map[string]any{}, "historyComplete": true, "completeness": map[string]any{}}}),
		{"event": map[string]any{"codexId": "codex-alpha", "eventSeq": "2", "occurredAtUnixMs": ms(), "itemStarted": map[string]any{"item": item("handoff-command", "turn-history-handoff", "ITEM_STATUS_RUNNING", "command", map[string]any{"argv": []any{"bash", "-lc", "printf handoff-output"}, "cwd": "/work/alpha"})}}},
		{"event": map[string]any{"codexId": "codex-alpha", "eventSeq": "3", "occurredAtUnixMs": ms(), "itemDelta": map[string]any{"turnId": "turn-history-handoff", "itemId": "handoff-command", "chunkSeq": "1", "commandOutput": map[string]any{"stream": "OUTPUT_STREAM_STDOUT", "text": "live bash output\n"}}}},
		{"event": map[string]any{"codexId": "codex-alpha", "eventSeq": "4", "occurredAtUnixMs": ms(), "itemCompleted": map[string]any{"item": item("handoff-tool", "turn-history-handoff", "ITEM_STATUS_COMPLETED", "tool", map[string]any{"toolName": "inspect_workspace", "summary": "Inspect project files", "resultSummary": "tool result from live stream"})}}},
		{"event": map[string]any{"codexId": "codex-alpha", "eventSeq": "1", "occurredAtUnixMs": ms(), "warningRaised": map[string]any{"warning": map[string]any{"code": "WARNING_CODE_RUNTIME_RESTARTED", "message": "offline", "metadata": map[string]any{"source": "fixture"}}}}},
	}
	for index, value := range frames {
		raw, err := json.Marshal(value)
		if err != nil {
			t.Fatal(err)
		}
		var frame remotev1.Frame
		if err := (protojson.UnmarshalOptions{DiscardUnknown: false}).Unmarshal(raw, &frame); err != nil {
			t.Fatalf("frame %d is not valid IDL ProtoJSON: %v\n%s", index, err, raw)
		}
	}
}

func historyHandoffTurn() map[string]any {
	return map[string]any{
		"turnId": "turn-history-handoff", "status": "TURN_STATUS_COMPLETED", "startedAtUnixMs": msOffset(-300), "completedAtUnixMs": ms(),
		"items":        []any{item("handoff-final-agent", "turn-history-handoff", "ITEM_STATUS_COMPLETED", "agentMessage", map[string]any{"text": "Final agent message from thin history"})},
		"completeness": map[string]any{}, "provenance": "PROVENANCE_KIND_LIVE_WIRE",
	}
}

func TestUnmaterializedHistoryErrorMatchesAppServer(t *testing.T) {
	want := "app-server RPC error -32600: thread thread-codex-created is not materialized yet; includeTurns is unavailable before first user message"
	if got := unmaterializedHistoryError("thread-codex-created"); got != want {
		t.Fatalf("error = %q, want %q", got, want)
	}
}

func TestOpenProjectFixtureScenarios(t *testing.T) {
	children, code, _ := directoryListing("/work/projects")
	if code != "" || len(children) != 4 {
		t.Fatalf("projects listing = %#v, code=%q", children, code)
	}
	if _, code, message := directoryListing("/home/test/123"); code != "ERROR_CODE_DIRECTORY_NOT_FOUND" || message != "directory does not exist: /home/test/123" {
		t.Fatalf("missing directory error = %q %q", code, message)
	}
	if got := sessionCandidates("/work/projects/import"); len(got) != 1 || got[0].(map[string]any)["managedCodexId"] != nil {
		t.Fatalf("import candidates = %#v", got)
	}
	if got := sessionCandidates("/work/projects/managed"); len(got) != 1 || got[0].(map[string]any)["managedCodexId"] != "codex-beta" {
		t.Fatalf("managed candidates = %#v", got)
	}
}

func TestFixtureRequiresExactWebSocketSubprotocol(t *testing.T) {
	f := newFixture()
	server := httptest.NewServer(http.HandlerFunc(f.connect))
	defer server.Close()
	url := "ws" + strings.TrimPrefix(server.URL, "http")
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	conn, response, err := websocket.Dial(ctx, url, nil)
	if conn != nil {
		conn.CloseNow()
	}
	if err == nil || response == nil || response.StatusCode != http.StatusUpgradeRequired {
		t.Fatalf("missing subprotocol should fail HTTP 426, response=%v err=%v", response, err)
	}

	conn, _, err = websocket.Dial(ctx, url, &websocket.DialOptions{Subprotocols: []string{subprotocol}})
	if err != nil {
		t.Fatalf("dial with protocol: %v", err)
	}
	defer conn.CloseNow()
	if got := conn.Subprotocol(); got != subprotocol {
		t.Fatalf("subprotocol = %q, want %q", got, subprotocol)
	}
	hello := map[string]any{"clientHello": map[string]any{"clientId": "fixture-test", "clientRunId": "run-1", "protocolVersion": map[string]any{"major": 1, "minor": 0}, "clientName": "fixture-test", "clientVersion": "1"}}
	raw, _ := json.Marshal(hello)
	if err := conn.Write(ctx, websocket.MessageText, raw); err != nil {
		t.Fatal(err)
	}
	_, raw, err = conn.Read(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var frame remotev1.Frame
	if err := protojson.Unmarshal(raw, &frame); err != nil || frame.GetServerHello() == nil {
		t.Fatalf("ServerHello = %s, err=%v", raw, err)
	}
}

func TestFixtureStoresEventsForResumeReplay(t *testing.T) {
	f := newFixture()
	f.mu.Lock()
	f.appendEventLocked("codex-alpha", map[string]any{"warningRaised": map[string]any{"warning": map[string]any{"code": "WARNING_CODE_RUNTIME_RESTARTED", "message": "one"}}}, nil)
	f.appendEventLocked("codex-alpha", map[string]any{"warningRaised": map[string]any{"warning": map[string]any{"code": "WARNING_CODE_RUNTIME_RESTARTED", "message": "two"}}}, nil)
	replay := f.eventsAfterLocked("codex-alpha", 1)
	f.mu.Unlock()
	if len(replay) != 1 || replay[0]["eventSeq"] != "2" {
		t.Fatalf("replay = %#v, want only seq 2", replay)
	}
}
