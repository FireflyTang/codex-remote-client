package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	remotev1 "github.com/FireflyTang/codex-remote-client/protocol/gen/go/codex/remote/v1"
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
