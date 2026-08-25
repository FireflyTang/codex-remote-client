package main

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/base64"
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
		response("unmanage", "unmanageCodex", map[string]any{"codex": managedCodex("codex-alpha", "Alpha workspace", "/work/alpha", "CODEX_STATUS_IDLE", "MANAGEMENT_STATE_UNMANAGED", ms()), "deduplicated": false}),
		response("rename", "renameCodex", map[string]any{"codex": managedCodex("codex-alpha", "Renamed workspace", "/work/alpha", "CODEX_STATUS_IDLE", "MANAGEMENT_STATE_MANAGED", ms()), "deduplicated": false}),
		response("forget", "forgetCodex", map[string]any{"codexId": "codex-alpha", "deduplicated": false}),
		response("workspace", "getWorkspace", map[string]any{"codexId": "codex-alpha", "workspaceRoot": "/work/alpha", "accessState": workspaceAccess(newWorkspaceFixture("ALLOWED", 1))}),
		// ProtoJSON omits default scalar strings. A root listing must therefore
		// not carry relativeDirectory, while a non-root listing still must.
		response("entries-root", "listWorkspaceEntries", map[string]any{"codexId": "codex-alpha", "entries": workspaceEntries(newWorkspaceFixture("ALLOWED", 1), ""), "page": map[string]any{}}),
		response("entries-child", "listWorkspaceEntries", map[string]any{"codexId": "codex-alpha", "relativeDirectory": "src", "entries": workspaceEntries(newWorkspaceFixture("ALLOWED", 1), "src"), "page": map[string]any{}}),
		response("read", "readWorkspaceTextFile", map[string]any{"entry": workspaceEntry("README.md", "README.md", "WORKSPACE_ENTRY_KIND_REGULAR_FILE", 28, "rev-readme-1", true, true), "utf8Text": "# Alpha workspace\n"}),
		response("write", "writeWorkspaceTextFile", map[string]any{"entry": workspaceEntry("notes.txt", "notes.txt", "WORKSPACE_ENTRY_KIND_REGULAR_FILE", 5, "rev-notes-2", true, true), "deduplicated": false}),
		response("upload", "uploadWorkspaceEntry", map[string]any{"entry": workspaceEntry("upload.txt", "upload.txt", "WORKSPACE_ENTRY_KIND_REGULAR_FILE", 4, "rev-upload-2", true, true), "deduplicated": false}),
		response("download", "downloadWorkspaceEntry", map[string]any{"entry": workspaceEntry("README.md", "README.md", "WORKSPACE_ENTRY_KIND_REGULAR_FILE", 28, "rev-readme-1", true, true), "kind": "WORKSPACE_DOWNLOAD_KIND_REGULAR_FILE", "filename": "README.md", "content": "IyBBbHBoYSB3b3Jrc3BhY2UK"}),
		{"event": map[string]any{"codexId": "codex-alpha", "eventSeq": "2", "occurredAtUnixMs": ms(), "itemStarted": map[string]any{"item": item("handoff-command", "turn-history-handoff", "ITEM_STATUS_RUNNING", "command", map[string]any{"argv": []any{"bash", "-lc", "printf handoff-output"}, "cwd": "/work/alpha"})}}},
		{"event": map[string]any{"codexId": "codex-alpha", "eventSeq": "3", "occurredAtUnixMs": ms(), "itemDelta": map[string]any{"turnId": "turn-history-handoff", "itemId": "handoff-command", "chunkSeq": "1", "commandOutput": map[string]any{"stream": "OUTPUT_STREAM_STDOUT", "text": "live bash output\n"}}}},
		{"event": map[string]any{"codexId": "codex-alpha", "eventSeq": "4", "occurredAtUnixMs": ms(), "itemCompleted": map[string]any{"item": item("handoff-tool", "turn-history-handoff", "ITEM_STATUS_COMPLETED", "tool", map[string]any{"toolName": "inspect_workspace", "summary": "Inspect project files", "resultSummary": "tool result from live stream"})}}},
		{"event": map[string]any{"codexId": "codex-alpha", "eventSeq": "1", "occurredAtUnixMs": ms(), "warningRaised": map[string]any{"warning": map[string]any{"code": "WARNING_CODE_RUNTIME_RESTARTED", "message": "offline", "metadata": map[string]any{"source": "fixture"}}}}},
		{"event": map[string]any{"codexId": "codex-alpha", "eventSeq": "2", "occurredAtUnixMs": ms(), "workspaceAccessStateUpdated": map[string]any{"accessState": workspaceAccess(newWorkspaceFixture("ALLOWED", 2))}}},
		{"event": map[string]any{"codexId": "codex-alpha", "eventSeq": "3", "occurredAtUnixMs": ms(), "codexForgotten": map[string]any{}}},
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

func TestUploadReservedFieldsAreRejectedByV112IDL(t *testing.T) {
	raw := []byte(`{"request":{"requestId":"reserved-upload","uploadWorkspaceEntry":{"codexId":"codex-alpha","destinationPath":"file.bin","kind":"WORKSPACE_UPLOAD_KIND_REGULAR_FILE","content":"AA==","condition":"WORKSPACE_WRITE_CONDITION_UPSERT","expectedQuiescenceToken":"q-1"}}}`)
	var frame remotev1.Frame
	if err := (protojson.UnmarshalOptions{DiscardUnknown: false}).Unmarshal(raw, &frame); err == nil {
		t.Fatal("v1.1.2 accepted reserved upload condition")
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
	hello := map[string]any{"clientHello": map[string]any{"clientId": "fixture-test", "clientRunId": "run-1", "protocolVersion": map[string]any{"major": 1, "minor": 1, "patch": 2}, "clientName": "fixture-test", "clientVersion": "1"}}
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
	if version := frame.GetServerHello().GetProtocolVersion(); version.GetMajor() != 1 || version.GetMinor() != 1 || version.GetPatch() != 2 {
		t.Fatalf("ServerHello protocol version = %v, want 1.1.2", version)
	}
}

func TestFixtureRejectsProtocolOneZero(t *testing.T) {
	f := newFixture()
	server := httptest.NewServer(http.HandlerFunc(f.connect))
	defer server.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	conn, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(server.URL, "http"), &websocket.DialOptions{Subprotocols: []string{subprotocol}})
	if err != nil {
		t.Fatal(err)
	}
	defer conn.CloseNow()
	raw, _ := json.Marshal(map[string]any{"clientHello": map[string]any{"clientId": "old", "clientRunId": "old", "protocolVersion": map[string]any{"major": 1}, "clientName": "old", "clientVersion": "1.0"}})
	if err := conn.Write(ctx, websocket.MessageText, raw); err != nil {
		t.Fatal(err)
	}
	_, raw, err = conn.Read(ctx)
	if err != nil || !strings.Contains(string(raw), "CLOSE_CODE_PROTOCOL_VERSION_UNSUPPORTED") {
		t.Fatalf("v1.0 was not explicitly rejected: frame=%s err=%v", raw, err)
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

func TestWorkspaceUploadPreservesBinaryBytesAndConditions(t *testing.T) {
	ws := newWorkspaceFixture("ALLOWED", 1)
	binary := []byte{0, 0xff, 0x80, 'x'}
	entry, code, message := mutateWorkspaceBytes(ws, "binary.bin", map[string]any{"content": base64.StdEncoding.EncodeToString(binary), "kind": "WORKSPACE_UPLOAD_KIND_REGULAR_FILE", "expectedQuiescenceToken": "q-1"})
	if code != "" || entry == nil {
		t.Fatalf("binary upload code=%q message=%q entry=%#v", code, message, entry)
	}
	if entry["textViewable"] != false {
		t.Fatalf("binary entry must not claim text viewability: %#v", entry)
	}
	_, kind, filename, got, code, message := downloadWorkspace(ws, "binary.bin")
	if code != "" || kind != "WORKSPACE_DOWNLOAD_KIND_REGULAR_FILE" || filename != "binary.bin" || !bytes.Equal(got, binary) {
		t.Fatalf("binary download kind=%q filename=%q bytes=%x code=%q message=%q", kind, filename, got, code, message)
	}
	_, code, _ = mutateWorkspaceBytes(ws, "binary.bin", map[string]any{"content": base64.StdEncoding.EncodeToString([]byte("replacement")), "kind": "WORKSPACE_UPLOAD_KIND_REGULAR_FILE", "expectedQuiescenceToken": "q-2"})
	if code != "" || string(ws.bytes["binary.bin"]) != "replacement" {
		t.Fatalf("unconditional replace code=%q bytes=%q", code, ws.bytes["binary.bin"])
	}
}

func TestWorkspaceZipRejectsBadTrailingEntryAtomically(t *testing.T) {
	ws := newWorkspaceFixture("ALLOWED", 1)
	var buffer bytes.Buffer
	writer := zip.NewWriter(&buffer)
	good, err := writer.Create("good.txt")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := good.Write([]byte("would be partial")); err != nil {
		t.Fatal(err)
	}
	bad, err := writer.Create("../escape.txt")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := bad.Write([]byte("bad")); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	_, code, _ := mutateWorkspaceBytes(ws, "archive", map[string]any{"content": base64.StdEncoding.EncodeToString(buffer.Bytes()), "kind": "WORKSPACE_UPLOAD_KIND_ZIP_DIRECTORY", "expectedQuiescenceToken": "q-1"})
	if code != "ERROR_CODE_WORKSPACE_ARCHIVE_INVALID" {
		t.Fatalf("bad zip code=%q", code)
	}
	if ws.entries["archive/good.txt"] != nil || ws.entries["archive"] != nil || ws.text["archive/good.txt"] != "" {
		t.Fatalf("bad ZIP leaked partial state: entries=%#v text=%#v", ws.entries, ws.text)
	}
}

func TestWorkspaceTextAndUploadPreconditionsAreUniform(t *testing.T) {
	ws := newWorkspaceFixture("ALLOWED", 1)
	if _, code, _ := mutateWorkspaceText(ws, "new.txt", "new", "unexpected", "q-1", "WORKSPACE_WRITE_CONDITION_UPSERT"); code != "ERROR_CODE_WORKSPACE_REVISION_CONFLICT" {
		t.Fatalf("upsert absent nonempty revision code=%q", code)
	}
	if _, code, _ := mutateWorkspaceText(ws, "new.txt", "new", "unexpected", "q-1", "WORKSPACE_WRITE_CONDITION_CREATE_ONLY"); code != "ERROR_CODE_WORKSPACE_REVISION_CONFLICT" {
		t.Fatalf("create nonempty revision code=%q", code)
	}
	if _, code, _ := mutateWorkspaceText(ws, "new.txt", "new", "", "q-1", "unknown"); code != "ERROR_CODE_INVALID_REQUEST" {
		t.Fatalf("unknown condition code=%q", code)
	}
	b64 := base64.StdEncoding.EncodeToString([]byte("x"))
	if _, code, _ := mutateWorkspaceBytes(ws, "missing/child.bin", map[string]any{"content": b64, "kind": "WORKSPACE_UPLOAD_KIND_REGULAR_FILE", "expectedQuiescenceToken": "q-1"}); code != "ERROR_CODE_WORKSPACE_ENTRY_NOT_FOUND" {
		t.Fatalf("missing parent code=%q", code)
	}
	if _, code, _ := mutateWorkspaceBytes(ws, "src", map[string]any{"content": b64, "kind": "WORKSPACE_UPLOAD_KIND_REGULAR_FILE", "expectedQuiescenceToken": "q-1"}); code != "ERROR_CODE_CONFLICT" {
		t.Fatalf("regular directory mismatch code=%q", code)
	}
	if _, code, _ := mutateWorkspaceBytes(ws, "reserved.bin", map[string]any{"content": b64, "kind": "WORKSPACE_UPLOAD_KIND_REGULAR_FILE", "condition": "WORKSPACE_WRITE_CONDITION_UPSERT", "expectedQuiescenceToken": "q-1"}); code != "ERROR_CODE_INVALID_REQUEST" {
		t.Fatalf("reserved upload condition code=%q", code)
	}
}

func TestWorkspaceZipReplaceAtomicallyReplacesSubtree(t *testing.T) {
	ws := newWorkspaceFixture("ALLOWED", 1)
	archive := func(name, body string) string {
		var buffer bytes.Buffer
		writer := zip.NewWriter(&buffer)
		file, err := writer.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := file.Write([]byte(body)); err != nil {
			t.Fatal(err)
		}
		if err := writer.Close(); err != nil {
			t.Fatal(err)
		}
		return base64.StdEncoding.EncodeToString(buffer.Bytes())
	}
	first := archive("old.txt", "old")
	entry, code, _ := mutateWorkspaceBytes(ws, "bundle", map[string]any{"content": first, "kind": "WORKSPACE_UPLOAD_KIND_ZIP_DIRECTORY", "expectedQuiescenceToken": "q-1"})
	if code != "" || ws.text["bundle/old.txt"] != "old" {
		t.Fatalf("initial ZIP code=%q tree=%#v", code, ws.text)
	}
	second := archive("new.txt", "new")
	_ = entry
	_, code, _ = mutateWorkspaceBytes(ws, "bundle", map[string]any{"content": second, "kind": "WORKSPACE_UPLOAD_KIND_ZIP_DIRECTORY", "expectedQuiescenceToken": "q-2"})
	if code != "" || ws.entries["bundle/old.txt"] != nil || ws.text["bundle/new.txt"] != "new" {
		t.Fatalf("replace code=%q entries=%#v text=%#v", code, ws.entries, ws.text)
	}
}

func TestBusyUnmanageUsesCodexBusyError(t *testing.T) {
	f := newFixture()
	server := httptest.NewServer(http.HandlerFunc(f.connect))
	defer server.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	conn, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(server.URL, "http"), &websocket.DialOptions{Subprotocols: []string{subprotocol}})
	if err != nil {
		t.Fatal(err)
	}
	defer conn.CloseNow()
	hello, _ := json.Marshal(map[string]any{"clientHello": map[string]any{"clientId": "fixture-test", "clientRunId": "busy", "protocolVersion": map[string]any{"major": 1, "minor": 1, "patch": 2}, "clientName": "fixture-test", "clientVersion": "1"}})
	if err := conn.Write(ctx, websocket.MessageText, hello); err != nil {
		t.Fatal(err)
	}
	for index := 0; index < 2; index++ {
		if _, _, err := conn.Read(ctx); err != nil {
			t.Fatal(err)
		}
	}
	request, _ := json.Marshal(map[string]any{"request": map[string]any{"requestId": "busy-unmanage", "unmanageCodex": map[string]any{"codexId": "codex-beta"}}})
	if err := conn.Write(ctx, websocket.MessageText, request); err != nil {
		t.Fatal(err)
	}
	_, raw, err := conn.Read(ctx)
	if err != nil || !strings.Contains(string(raw), "ERROR_CODE_CODEX_BUSY") {
		t.Fatalf("busy unmanage response=%s err=%v", raw, err)
	}
}
