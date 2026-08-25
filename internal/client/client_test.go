package client

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/FireflyTang/codex-remote-client/internal/transport"
	remotev1 "github.com/FireflyTang/codex-remote-protocol/gen/go/codex/remote/v1"
	"github.com/coder/websocket"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
)

type readResult struct {
	typ websocket.MessageType
	raw []byte
	err error
}

type fakeConn struct {
	reads  chan readResult
	writes chan []byte
	closed chan struct{}
	once   sync.Once
}

// delayedConn models a transport whose Read has already acquired a frame and
// returns it only after cancellation and Close. This is the adversarial shape
// needed to prove generation isolation deterministically.
type delayedConn struct {
	reads    chan readResult
	writes   chan []byte
	release  chan struct{}
	delayed  readResult
	blockAt  int32
	readCall atomic.Int32
}

func newDelayedConn(run, connection string, blockAt int32, delayed *remotev1.Frame) *delayedConn {
	d := &delayedConn{reads: make(chan readResult, 16), writes: make(chan []byte, 16), release: make(chan struct{}), blockAt: blockAt}
	raw, err := protojson.Marshal(delayed)
	if err != nil {
		panic(err)
	}
	d.delayed = readResult{typ: websocket.MessageText, raw: raw}
	hello, err := protojson.Marshal(&remotev1.Frame{Payload: &remotev1.Frame_ServerHello{ServerHello: validServerHello(run, connection)}})
	if err != nil {
		panic(err)
	}
	d.reads <- readResult{typ: websocket.MessageText, raw: hello}
	return d
}

func (d *delayedConn) Read(ctx context.Context) (websocket.MessageType, []byte, error) {
	if d.readCall.Add(1) == d.blockAt {
		<-d.release // deliberately ignore cancellation and Close
		return d.delayed.typ, d.delayed.raw, d.delayed.err
	}
	select {
	case r := <-d.reads:
		return r.typ, r.raw, r.err
	case <-ctx.Done():
		return 0, nil, ctx.Err()
	}
}

func (d *delayedConn) Write(ctx context.Context, typ websocket.MessageType, raw []byte) error {
	copyRaw := append([]byte(nil), raw...)
	select {
	case d.writes <- copyRaw:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (d *delayedConn) Close(websocket.StatusCode, string) error { return nil }

func (d *delayedConn) send(frame *remotev1.Frame) {
	raw, err := protojson.Marshal(frame)
	if err != nil {
		panic(err)
	}
	d.reads <- readResult{typ: websocket.MessageText, raw: raw}
}

func (d *delayedConn) receive(t *testing.T) *remotev1.Frame {
	t.Helper()
	select {
	case raw := <-d.writes:
		frame := new(remotev1.Frame)
		if err := protojson.Unmarshal(raw, frame); err != nil {
			t.Fatal(err)
		}
		return frame
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for delayed connection write")
		return nil
	}
}

func newFakeConn(run, connection string) *fakeConn {
	f := &fakeConn{reads: make(chan readResult, 128), writes: make(chan []byte, 128), closed: make(chan struct{})}
	f.send(&remotev1.Frame{Payload: &remotev1.Frame_ServerHello{ServerHello: validServerHello(run, connection)}})
	return f
}

func validServerHello(run, connection string) *remotev1.ServerHello {
	return &remotev1.ServerHello{
		ConnectionId: connection, HostId: "host", HostRunId: run,
		ProtocolVersion: &remotev1.ProtocolVersion{Major: 1, Minor: 1, Patch: 2},
		Runtime:         &remotev1.RuntimeInfo{Status: remotev1.RuntimeStatus_RUNTIME_STATUS_READY}, Capabilities: &remotev1.Capabilities{},
		HeartbeatIntervalMs: 10, ConnectionTimeoutMs: 30, MaxFrameBytes: 1 << 20,
	}
}

func (f *fakeConn) Read(ctx context.Context) (websocket.MessageType, []byte, error) {
	select {
	case r := <-f.reads:
		return r.typ, r.raw, r.err
	case <-f.closed:
		return 0, nil, errors.New("fake connection closed")
	case <-ctx.Done():
		return 0, nil, ctx.Err()
	}
}

func (f *fakeConn) Write(ctx context.Context, typ websocket.MessageType, raw []byte) error {
	if typ != websocket.MessageText {
		return errors.New("non-text client write")
	}
	copyRaw := append([]byte(nil), raw...)
	select {
	case f.writes <- copyRaw:
		return nil
	case <-f.closed:
		return errors.New("fake connection closed")
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (f *fakeConn) Close(websocket.StatusCode, string) error {
	f.once.Do(func() { close(f.closed) })
	return nil
}

func (f *fakeConn) send(frame *remotev1.Frame) {
	raw, err := protojson.Marshal(frame)
	if err != nil {
		panic(err)
	}
	f.reads <- readResult{typ: websocket.MessageText, raw: raw}
}

func (f *fakeConn) sendRaw(raw string) {
	f.reads <- readResult{typ: websocket.MessageText, raw: []byte(raw)}
}

func (f *fakeConn) disconnect(err error) { f.reads <- readResult{err: err} }

func (f *fakeConn) receive(t *testing.T) *remotev1.Frame {
	t.Helper()
	select {
	case raw := <-f.writes:
		frame := new(remotev1.Frame)
		if err := protojson.Unmarshal(raw, frame); err != nil {
			t.Fatalf("decode client frame: %v", err)
		}
		return frame
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for client frame")
		return nil
	}
}

func newTestClient(t *testing.T, conns ...transport.Connection) *Client {
	t.Helper()
	queue := make(chan transport.Connection, len(conns))
	for _, conn := range conns {
		queue <- conn
	}
	c, err := New(Config{ClientID: "client", ClientRunID: "client-run", ClientName: "test", ClientVersion: "1", Dial: func(ctx context.Context) (transport.Connection, error) {
		select {
		case conn := <-queue:
			return conn, nil
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}})
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func connectTestClient(t *testing.T, c *Client, f *fakeConn) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := c.Connect(ctx); err != nil {
		t.Fatal(err)
	}
	frame := f.receive(t)
	if h := frame.GetClientHello(); h == nil || h.ClientId != "client" || h.ClientRunId != "client-run" || h.ProtocolVersion.Major != 1 || h.ProtocolVersion.Minor != 1 || h.ProtocolVersion.Patch != 2 {
		t.Fatalf("ClientHello = %+v", frame)
	}
}

func TestStrictHandshake(t *testing.T) {
	t.Run("valid", func(t *testing.T) {
		f := newFakeConn("run", "conn")
		c := newTestClient(t, f)
		connectTestClient(t, c, f)
		if h := c.ServerHello(); h == nil || h.HostRunId != "run" {
			t.Fatalf("ServerHello = %+v", h)
		}
		_ = c.Close()
	})
	t.Run("event first", func(t *testing.T) {
		f := &fakeConn{reads: make(chan readResult, 1), writes: make(chan []byte, 2), closed: make(chan struct{})}
		f.send(&remotev1.Frame{Payload: &remotev1.Frame_Event{Event: &remotev1.Event{CodexId: "c"}}})
		c := newTestClient(t, f)
		err := c.Connect(context.Background())
		if !errors.Is(err, ErrProtocol) {
			t.Fatalf("handshake error = %v", err)
		}
	})
	t.Run("binary first", func(t *testing.T) {
		f := &fakeConn{reads: make(chan readResult, 1), writes: make(chan []byte, 2), closed: make(chan struct{})}
		f.reads <- readResult{typ: websocket.MessageBinary, raw: []byte("x")}
		c := newTestClient(t, f)
		if err := c.Connect(context.Background()); !errors.Is(err, ErrProtocol) {
			t.Fatalf("handshake error = %v", err)
		}
	})
	t.Run("wrong version", func(t *testing.T) {
		f := newFakeConn("run", "conn")
		<-f.reads
		f.send(&remotev1.Frame{Payload: &remotev1.Frame_ServerHello{ServerHello: &remotev1.ServerHello{ConnectionId: "c", HostId: "h", HostRunId: "r", ProtocolVersion: &remotev1.ProtocolVersion{Major: 2}}}})
		c := newTestClient(t, f)
		if err := c.Connect(context.Background()); !errors.Is(err, ErrProtocol) {
			t.Fatalf("handshake error = %v", err)
		}
	})
	t.Run("required baseline", func(t *testing.T) {
		mutations := map[string]func(*remotev1.ServerHello){
			"runtime":         func(h *remotev1.ServerHello) { h.Runtime = nil },
			"capability":      func(h *remotev1.ServerHello) { h.Capabilities = nil },
			"heartbeat":       func(h *remotev1.ServerHello) { h.HeartbeatIntervalMs = 0 },
			"timeout":         func(h *remotev1.ServerHello) { h.ConnectionTimeoutMs = 0 },
			"frame limit":     func(h *remotev1.ServerHello) { h.MaxFrameBytes = 0 },
			"timing relation": func(h *remotev1.ServerHello) { h.ConnectionTimeoutMs = h.HeartbeatIntervalMs },
		}
		for name, mutate := range mutations {
			t.Run(name, func(t *testing.T) {
				f := &fakeConn{reads: make(chan readResult, 1), writes: make(chan []byte, 2), closed: make(chan struct{})}
				hello := proto.Clone(validServerHello("run", "conn")).(*remotev1.ServerHello)
				mutate(hello)
				f.send(&remotev1.Frame{Payload: &remotev1.Frame_ServerHello{ServerHello: hello}})
				c := newTestClient(t, f)
				if err := c.Connect(context.Background()); !errors.Is(err, ErrProtocol) {
					t.Fatalf("handshake error = %v", err)
				}
			})
		}
	})
	t.Run("accepts complete workspace capabilities", func(t *testing.T) {
		f := newFakeConn("run", "conn")
		server := validServerHello("run", "conn")
		server.Capabilities.Workspace = &remotev1.WorkspaceCapabilities{MaxTextFileBytes: 1, MaxInlineUploadBytes: 1, MaxInlineDownloadBytes: 1, MaxArchiveExpandedBytes: 1, MaxArchiveEntryCount: 1}
		<-f.reads
		f.send(&remotev1.Frame{Payload: &remotev1.Frame_ServerHello{ServerHello: server}})
		c := newTestClient(t, f)
		if err := c.Connect(context.Background()); err != nil {
			t.Fatal(err)
		}
		_ = f.receive(t)
		_ = c.Close()
	})
	t.Run("rejects incomplete workspace capabilities", func(t *testing.T) {
		f := newFakeConn("run", "conn")
		server := validServerHello("run", "conn")
		server.Capabilities.Workspace = &remotev1.WorkspaceCapabilities{MaxTextFileBytes: 1, MaxInlineUploadBytes: 1, MaxInlineDownloadBytes: 1, MaxArchiveExpandedBytes: 1}
		<-f.reads
		f.send(&remotev1.Frame{Payload: &remotev1.Frame_ServerHello{ServerHello: server}})
		c := newTestClient(t, f)
		if err := c.Connect(context.Background()); !errors.Is(err, ErrProtocol) {
			t.Fatalf("handshake error = %v", err)
		}
		_ = f.receive(t)
	})
}

func TestConcurrentRPCMultiplexesOutOfOrderResponses(t *testing.T) {
	f := newFakeConn("run", "conn")
	c := newTestClient(t, f)
	connectTestClient(t, c, f)
	defer c.Close()

	type result struct {
		id, title string
		err       error
	}
	results := make(chan result, 2)
	go func() {
		v, err := c.GetHost(context.Background(), "one", nil)
		title := ""
		if v != nil && v.Host != nil {
			title = v.Host.Name
		}
		results <- result{id: "one", title: title, err: err}
	}()
	go func() {
		v, err := c.ListCodexes(context.Background(), "two", nil)
		title := ""
		if v != nil && len(v.Codexes) != 0 {
			title = v.Codexes[0].Title
		}
		results <- result{id: "two", title: title, err: err}
	}()
	requests := map[string]*remotev1.Request{}
	for len(requests) < 2 {
		r := f.receive(t).GetRequest()
		requests[r.RequestId] = r
	}
	if requests["one"].GetGetHost() == nil || requests["two"].GetListCodexes() == nil {
		t.Fatalf("requests = %+v", requests)
	}
	f.send(responseFrame("two", &remotev1.Response_ListCodexes{ListCodexes: &remotev1.ListCodexesResponse{Codexes: []*remotev1.Codex{{Title: "second"}}}}))
	f.send(responseFrame("one", &remotev1.Response_GetHost{GetHost: &remotev1.GetHostResponse{Host: &remotev1.HostInfo{Name: "first"}}}))
	got := map[string]string{}
	for i := 0; i < 2; i++ {
		r := <-results
		if r.err != nil {
			t.Fatal(r.err)
		}
		got[r.id] = r.title
	}
	if got["one"] != "first" || got["two"] != "second" {
		t.Fatalf("results = %+v", got)
	}
}

func TestRPCErrorAndDuplicateInflightID(t *testing.T) {
	f := newFakeConn("run", "conn")
	c := newTestClient(t, f)
	connectTestClient(t, c, f)
	defer c.Close()
	firstDone := make(chan error, 1)
	go func() {
		_, err := c.StartTurn(context.Background(), "same", &remotev1.StartTurnRequest{CodexId: "c"})
		firstDone <- err
	}()
	_ = f.receive(t)
	if _, err := c.StartTurn(context.Background(), "same", &remotev1.StartTurnRequest{CodexId: "c"}); !errors.Is(err, ErrRequestIDInUse) {
		t.Fatalf("duplicate request error = %v", err)
	}
	f.send(responseFrame("same", &remotev1.Response_Error{Error: &remotev1.Error{Code: remotev1.ErrorCode_ERROR_CODE_TURN_ALREADY_RUNNING, Message: "already running"}}))
	err := <-firstDone
	var rpc *RPCError
	if !errors.As(err, &rpc) || rpc.Detail.Code != remotev1.ErrorCode_ERROR_CODE_TURN_ALREADY_RUNNING || rpc.Error() == "" {
		t.Fatalf("RPC error = %#v / %v", rpc, err)
	}
}

func TestPingPongAndRemoteClose(t *testing.T) {
	f := newFakeConn("run", "conn")
	c := newTestClient(t, f)
	connectTestClient(t, c, f)
	c.SetForegroundCodexIDs([]string{"codex-b", "codex-a", "codex-a", ""})
	f.send(&remotev1.Frame{Payload: &remotev1.Frame_Ping{Ping: &remotev1.Ping{Nonce: 7, SentAtUnixMs: 100}}})
	if pong := f.receive(t).GetPong(); pong == nil || pong.Nonce != 7 || pong.PingSentAtUnixMs != 100 || !equalStringSlices(pong.ForegroundCodexIds, []string{"codex-a", "codex-b"}) {
		t.Fatalf("automatic Pong = %+v", pong)
	}
	pingResult := make(chan *remotev1.Pong, 1)
	go func() { pong, _ := c.Ping(context.Background(), 8); pingResult <- pong }()
	if ping := f.receive(t).GetPing(); ping == nil || ping.Nonce != 8 {
		t.Fatalf("Ping = %+v", ping)
	}
	f.send(&remotev1.Frame{Payload: &remotev1.Frame_Pong{Pong: &remotev1.Pong{Nonce: 8}}})
	if pong := <-pingResult; pong == nil || pong.Nonce != 8 {
		t.Fatalf("Pong = %+v", pong)
	}
	done := c.Done()
	f.send(&remotev1.Frame{Payload: &remotev1.Frame_Close{Close: &remotev1.Close{Code: remotev1.CloseCode_CLOSE_CODE_SLOW_CONSUMER, Message: "slow", ReconnectAllowed: true, RetryAfterMs: 20}}})
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("Done did not close")
	}
	var remote *RemoteCloseError
	if !errors.As(c.Err(), &remote) || !remote.Close.ReconnectAllowed || remote.Error() == "" {
		t.Fatalf("close error = %v", c.Err())
	}
}

func equalStringSlices(got, want []string) bool {
	if len(got) != len(want) {
		return false
	}
	for i := range got {
		if got[i] != want[i] {
			return false
		}
	}
	return true
}

func TestWatchReducerAndExplicitReconnectRewatch(t *testing.T) {
	f1 := newFakeConn("host-run", "conn-1")
	f2 := newFakeConn("host-run", "conn-2")
	c := newTestClient(t, f1, f2)
	connectTestClient(t, c, f1)

	watchDone := make(chan error, 1)
	go func() {
		_, err := c.WatchCodex(context.Background(), "watch", &remotev1.WatchCodexRequest{CodexId: "c"})
		watchDone <- err
	}()
	watchRequest := f1.receive(t).GetRequest()
	if watchRequest.GetWatchCodex().AfterEventSeq != nil {
		t.Fatal("initial watch unexpectedly sent cursor")
	}
	f1.send(responseFrame("watch", &remotev1.Response_WatchCodex{WatchCodex: &remotev1.WatchCodexResponse{CodexId: "c", Mode: remotev1.WatchMode_WATCH_MODE_RESET, ResetReason: remotev1.WatchResetReason_WATCH_RESET_REASON_INITIAL_WATCH, HeadEventSeq: 1, ResetView: &remotev1.CurrentView{Codex: &remotev1.Codex{CodexId: "c", Title: "reset"}, HeadEventSeq: 1}}}))
	if err := <-watchDone; err != nil {
		t.Fatal(err)
	}
	if v, ok := c.CurrentView("c"); !ok || v.Codex.Title != "reset" {
		t.Fatalf("reset state = %+v, %v", v, ok)
	}
	f1.send(&remotev1.Frame{Payload: &remotev1.Frame_Event{Event: &remotev1.Event{CodexId: "c", EventSeq: 2, Event: &remotev1.Event_PendingRequestUpdated{PendingRequestUpdated: &remotev1.PendingRequestUpdated{Request: &remotev1.PendingRequest{Request: &remotev1.PendingRequest_Approval{Approval: &remotev1.Approval{ApprovalId: "a", Status: remotev1.ApprovalStatus_APPROVAL_STATUS_PENDING, Title: "Allow?", Command: []string{"go", "test"}}}}}}}}})
	select {
	case <-c.Events():
	case <-time.After(time.Second):
		t.Fatal("event not published")
	}
	if v, _ := c.CurrentView("c"); len(v.PendingRequests) != 1 || v.PendingRequests[0].GetApproval().Title != "Allow?" {
		t.Fatalf("pending state = %+v", v)
	}

	done := c.Done()
	f1.disconnect(errors.New("network down"))
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("disconnect not observed")
	}
	reconnectDone := make(chan error, 1)
	go func() { reconnectDone <- c.Reconnect(context.Background()) }()
	if f2.receive(t).GetClientHello() == nil {
		t.Fatal("reconnect ClientHello missing")
	}
	rewatch := f2.receive(t).GetRequest()
	wr := rewatch.GetWatchCodex()
	if wr == nil || wr.AfterEventSeq == nil || *wr.AfterEventSeq != 2 || wr.AfterHostRunId != "host-run" {
		t.Fatalf("rewatch request = %+v", rewatch)
	}
	f2.send(responseFrame(rewatch.RequestId, &remotev1.Response_WatchCodex{WatchCodex: &remotev1.WatchCodexResponse{CodexId: "c", Mode: remotev1.WatchMode_WATCH_MODE_RESUMED, HeadEventSeq: 2, ReplayFromEventSeq: 3}}))
	if err := <-reconnectDone; err != nil {
		t.Fatal(err)
	}
	f2.send(&remotev1.Frame{Payload: &remotev1.Frame_Event{Event: &remotev1.Event{CodexId: "c", EventSeq: 3, Event: &remotev1.Event_CodexUpdated{CodexUpdated: &remotev1.CodexUpdated{Codex: &remotev1.Codex{CodexId: "c", Title: "live"}}}}}})
	select {
	case <-c.Events():
	case <-time.After(time.Second):
		t.Fatal("post-reconnect event missing")
	}
	if v, _ := c.CurrentView("c"); v.HeadEventSeq != 3 || v.Codex.Title != "live" {
		t.Fatalf("resumed state = %+v", v)
	}
	_ = c.Close()
}

func TestDisconnectedSideEffectIsNotBlindlyRetried(t *testing.T) {
	f1 := newFakeConn("run", "one")
	f2 := newFakeConn("run", "two")
	c := newTestClient(t, f1, f2)
	connectTestClient(t, c, f1)
	result := make(chan error, 1)
	go func() {
		_, err := c.StartTurn(context.Background(), "stable-id", &remotev1.StartTurnRequest{CodexId: "c"})
		result <- err
	}()
	if req := f1.receive(t).GetRequest(); req == nil || req.RequestId != "stable-id" {
		t.Fatalf("request = %+v", req)
	}
	f1.disconnect(errors.New("ambiguous outcome"))
	if err := <-result; !errors.Is(err, ErrDisconnected) {
		t.Fatalf("ambiguous result = %v", err)
	}
	if err := c.Reconnect(context.Background()); err != nil {
		t.Fatal(err)
	}
	if f2.receive(t).GetClientHello() == nil {
		t.Fatal("second ClientHello missing")
	}
	select {
	case raw := <-f2.writes:
		t.Fatalf("side effect was blindly retried: %s", raw)
	case <-time.After(30 * time.Millisecond):
	}
	retry := make(chan error, 1)
	go func() {
		_, err := c.StartTurn(context.Background(), "stable-id", &remotev1.StartTurnRequest{CodexId: "c"})
		retry <- err
	}()
	if req := f2.receive(t).GetRequest(); req == nil || req.RequestId != "stable-id" {
		t.Fatalf("deliberate retry = %+v", req)
	}
	f2.send(responseFrame("stable-id", &remotev1.Response_StartTurn{StartTurn: &remotev1.StartTurnResponse{TurnId: "t", Deduplicated: true}}))
	if err := <-retry; err != nil {
		t.Fatal(err)
	}
	_ = c.Close()
}

func TestHostRestartRewatchAcceptsResetReplacement(t *testing.T) {
	f1 := newFakeConn("run-1", "one")
	f2 := newFakeConn("run-2", "two")
	c := newTestClient(t, f1, f2)
	connectTestClient(t, c, f1)
	watchDone := make(chan error, 1)
	go func() {
		_, err := c.WatchCodex(context.Background(), "watch", &remotev1.WatchCodexRequest{CodexId: "c"})
		watchDone <- err
	}()
	_ = f1.receive(t)
	f1.send(responseFrame("watch", &remotev1.Response_WatchCodex{WatchCodex: &remotev1.WatchCodexResponse{CodexId: "c", Mode: remotev1.WatchMode_WATCH_MODE_RESET, ResetReason: remotev1.WatchResetReason_WATCH_RESET_REASON_INITIAL_WATCH, HeadEventSeq: 5, ResetView: &remotev1.CurrentView{Codex: &remotev1.Codex{CodexId: "c", Title: "old"}, HeadEventSeq: 5}}}))
	if err := <-watchDone; err != nil {
		t.Fatal(err)
	}
	f1.disconnect(errors.New("restart"))
	select {
	case <-c.Done():
	case <-time.After(time.Second):
		t.Fatal("disconnect not observed")
	}
	reconnected := make(chan error, 1)
	go func() { reconnected <- c.Reconnect(context.Background()) }()
	_ = f2.receive(t)
	rewatch := f2.receive(t).GetRequest()
	if req := rewatch.GetWatchCodex(); req.AfterHostRunId != "run-1" || req.AfterEventSeq == nil || *req.AfterEventSeq != 5 {
		t.Fatalf("paired old-run cursor = %+v", req)
	}
	f2.send(responseFrame(rewatch.RequestId, &remotev1.Response_WatchCodex{WatchCodex: &remotev1.WatchCodexResponse{CodexId: "c", Mode: remotev1.WatchMode_WATCH_MODE_RESET, ResetReason: remotev1.WatchResetReason_WATCH_RESET_REASON_HOST_RESTARTED, HeadEventSeq: 1, ResetView: &remotev1.CurrentView{Codex: &remotev1.Codex{CodexId: "c", Title: "new"}, HeadEventSeq: 1}}}))
	if err := <-reconnected; err != nil {
		t.Fatal(err)
	}
	if v, _ := c.CurrentView("c"); v.Codex.Title != "new" || v.HeadEventSeq != 1 {
		t.Fatalf("restart RESET state = %+v", v)
	}
	_ = c.Close()
}

func TestStaleGenerationCannotDispatchIntoReplacement(t *testing.T) {
	t.Run("response cannot satisfy reused request ID", func(t *testing.T) {
		oldResponse := responseFrame("same", &remotev1.Response_GetHost{GetHost: &remotev1.GetHostResponse{Host: &remotev1.HostInfo{Name: "stale"}}})
		old := newDelayedConn("run", "old", 2, oldResponse)
		fresh := newFakeConn("run", "new")
		c := newTestClient(t, old, fresh)
		if err := c.Connect(context.Background()); err != nil {
			t.Fatal(err)
		}
		if old.receive(t).GetClientHello() == nil {
			t.Fatal("old ClientHello missing")
		}
		oldResult := make(chan error, 1)
		go func() { _, err := c.GetHost(context.Background(), "same", nil); oldResult <- err }()
		if req := old.receive(t).GetRequest(); req == nil || req.RequestId != "same" {
			t.Fatalf("old request = %+v", req)
		}
		if err := c.Reconnect(context.Background()); err != nil {
			t.Fatal(err)
		}
		if fresh.receive(t).GetClientHello() == nil {
			t.Fatal("new ClientHello missing")
		}
		select {
		case err := <-oldResult:
			if !errors.Is(err, ErrDisconnected) {
				t.Fatalf("old result = %v", err)
			}
		case <-time.After(time.Second):
			t.Fatal("old request not failed")
		}
		newResult := make(chan *remotev1.GetHostResponse, 1)
		newError := make(chan error, 1)
		go func() { v, err := c.GetHost(context.Background(), "same", nil); newResult <- v; newError <- err }()
		if req := fresh.receive(t).GetRequest(); req == nil || req.RequestId != "same" {
			t.Fatalf("new request = %+v", req)
		}
		close(old.release)
		select {
		case result := <-newResult:
			t.Fatalf("stale response completed new request: %+v", result)
		case <-time.After(30 * time.Millisecond):
		}
		fresh.send(responseFrame("same", &remotev1.Response_GetHost{GetHost: &remotev1.GetHostResponse{Host: &remotev1.HostInfo{Name: "fresh"}}}))
		if result := <-newResult; result == nil || result.Host.Name != "fresh" {
			t.Fatalf("new result = %+v", result)
		}
		if err := <-newError; err != nil {
			t.Fatal(err)
		}
		_ = c.Close()
	})

	t.Run("event cannot mutate replacement state", func(t *testing.T) {
		staleEvent := &remotev1.Frame{Payload: &remotev1.Frame_Event{Event: &remotev1.Event{CodexId: "c", EventSeq: 2, Event: &remotev1.Event_CodexUpdated{CodexUpdated: &remotev1.CodexUpdated{Codex: &remotev1.Codex{CodexId: "c", Title: "stale"}}}}}}
		old := newDelayedConn("run", "old", 3, staleEvent)
		fresh := newFakeConn("run", "new")
		c := newTestClient(t, old, fresh)
		if err := c.Connect(context.Background()); err != nil {
			t.Fatal(err)
		}
		_ = old.receive(t)
		watchDone := make(chan error, 1)
		go func() {
			_, err := c.WatchCodex(context.Background(), "watch", &remotev1.WatchCodexRequest{CodexId: "c"})
			watchDone <- err
		}()
		_ = old.receive(t)
		old.send(responseFrame("watch", &remotev1.Response_WatchCodex{WatchCodex: &remotev1.WatchCodexResponse{CodexId: "c", Mode: remotev1.WatchMode_WATCH_MODE_RESET, ResetReason: remotev1.WatchResetReason_WATCH_RESET_REASON_INITIAL_WATCH, HeadEventSeq: 1, ResetView: &remotev1.CurrentView{Codex: &remotev1.Codex{CodexId: "c", Title: "baseline"}, HeadEventSeq: 1}}}))
		if err := <-watchDone; err != nil {
			t.Fatal(err)
		}
		reconnectDone := make(chan error, 1)
		go func() { reconnectDone <- c.Reconnect(context.Background()) }()
		_ = fresh.receive(t)
		rewatch := fresh.receive(t).GetRequest()
		fresh.send(responseFrame(rewatch.RequestId, &remotev1.Response_WatchCodex{WatchCodex: &remotev1.WatchCodexResponse{CodexId: "c", Mode: remotev1.WatchMode_WATCH_MODE_RESUMED, HeadEventSeq: 1, ReplayFromEventSeq: 2}}))
		if err := <-reconnectDone; err != nil {
			t.Fatal(err)
		}
		close(old.release)
		select {
		case event := <-c.Events():
			t.Fatalf("stale event was published: %+v", event)
		case <-time.After(30 * time.Millisecond):
		}
		if view, _ := c.CurrentView("c"); view.Codex.Title != "baseline" || view.HeadEventSeq != 1 {
			t.Fatalf("stale state mutation = %+v", view)
		}
		fresh.send(&remotev1.Frame{Payload: &remotev1.Frame_Event{Event: &remotev1.Event{CodexId: "c", EventSeq: 2, Event: &remotev1.Event_CodexUpdated{CodexUpdated: &remotev1.CodexUpdated{Codex: &remotev1.Codex{CodexId: "c", Title: "fresh"}}}}}})
		select {
		case event := <-c.Events():
			if event.EventSeq != 2 {
				t.Fatalf("fresh event = %+v", event)
			}
		case <-time.After(time.Second):
			t.Fatal("fresh event missing")
		}
		if view, _ := c.CurrentView("c"); view.Codex.Title != "fresh" {
			t.Fatalf("fresh state = %+v", view)
		}
		_ = c.Close()
	})

	t.Run("ping cannot emit Pong after replacement", func(t *testing.T) {
		stalePing := &remotev1.Frame{Payload: &remotev1.Frame_Ping{Ping: &remotev1.Ping{Nonce: 77, SentAtUnixMs: 1}}}
		old := newDelayedConn("run", "old", 2, stalePing)
		fresh := newFakeConn("run", "new")
		c := newTestClient(t, old, fresh)
		if err := c.Connect(context.Background()); err != nil {
			t.Fatal(err)
		}
		_ = old.receive(t)
		if err := c.Reconnect(context.Background()); err != nil {
			t.Fatal(err)
		}
		_ = fresh.receive(t)
		close(old.release)
		select {
		case raw := <-old.writes:
			t.Fatalf("stale generation wrote Pong: %s", raw)
		case <-time.After(30 * time.Millisecond):
		}
		select {
		case raw := <-fresh.writes:
			t.Fatalf("stale generation wrote on new connection: %s", raw)
		case <-time.After(30 * time.Millisecond):
		}
		_ = c.Close()
	})

	t.Run("Pong cannot satisfy reused nonce after replacement", func(t *testing.T) {
		stalePong := &remotev1.Frame{Payload: &remotev1.Frame_Pong{Pong: &remotev1.Pong{Nonce: 88, PongSentAtUnixMs: 1}}}
		old := newDelayedConn("run", "old", 2, stalePong)
		fresh := newFakeConn("run", "new")
		c := newTestClient(t, old, fresh)
		if err := c.Connect(context.Background()); err != nil {
			t.Fatal(err)
		}
		_ = old.receive(t)
		if err := c.Reconnect(context.Background()); err != nil {
			t.Fatal(err)
		}
		_ = fresh.receive(t)
		pongResult := make(chan *remotev1.Pong, 1)
		pongError := make(chan error, 1)
		go func() { pong, err := c.Ping(context.Background(), 88); pongResult <- pong; pongError <- err }()
		if ping := fresh.receive(t).GetPing(); ping == nil || ping.Nonce != 88 {
			t.Fatalf("new Ping = %+v", ping)
		}
		close(old.release)
		select {
		case pong := <-pongResult:
			t.Fatalf("stale Pong satisfied new Ping: %+v", pong)
		case <-time.After(30 * time.Millisecond):
		}
		fresh.send(&remotev1.Frame{Payload: &remotev1.Frame_Pong{Pong: &remotev1.Pong{Nonce: 88, PongSentAtUnixMs: 2}}})
		if pong := <-pongResult; pong == nil || pong.PongSentAtUnixMs != 2 {
			t.Fatalf("fresh Pong = %+v", pong)
		}
		if err := <-pongError; err != nil {
			t.Fatal(err)
		}
		_ = c.Close()
	})
}

func TestLateResponseAfterDeadlineDoesNotCorruptMultiplexer(t *testing.T) {
	f := newFakeConn("run", "conn")
	c := newTestClient(t, f)
	connectTestClient(t, c, f)
	defer c.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Millisecond)
	defer cancel()
	first := make(chan error, 1)
	go func() { _, err := c.GetHost(ctx, "late", nil); first <- err }()
	_ = f.receive(t)
	if err := <-first; !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("deadline result = %v", err)
	}
	reuseCtx, reuseCancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer reuseCancel()
	if _, err := c.GetHost(reuseCtx, "late", nil); !errors.Is(err, ErrRequestIDInUse) {
		t.Fatalf("request ID awaiting late response was reusable: %v", err)
	}
	f.send(responseFrame("late", &remotev1.Response_GetHost{GetHost: &remotev1.GetHostResponse{Host: &remotev1.HostInfo{Name: "ignored"}}}))
	second := make(chan error, 1)
	go func() { _, err := c.GetHost(context.Background(), "next", nil); second <- err }()
	_ = f.receive(t)
	f.send(responseFrame("next", &remotev1.Response_GetHost{GetHost: &remotev1.GetHostResponse{Host: &remotev1.HostInfo{Name: "ok"}}}))
	if err := <-second; err != nil {
		t.Fatal(err)
	}
	secondTimeout, secondCancel := context.WithTimeout(context.Background(), 10*time.Millisecond)
	defer secondCancel()
	secondLate := make(chan error, 1)
	go func() { _, err := c.GetHost(secondTimeout, "late", nil); secondLate <- err }()
	if req := f.receive(t).GetRequest(); req == nil || req.RequestId != "late" {
		t.Fatalf("reused request = %+v", req)
	}
	if err := <-secondLate; !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("second timeout = %v", err)
	}
	c.mu.RLock()
	_, retired := c.retired["late"]
	occurrences := 0
	for _, id := range c.retiredFIFO {
		if id == "late" {
			occurrences++
		}
	}
	c.mu.RUnlock()
	if !retired || occurrences != 1 {
		t.Fatalf("reused timeout tombstone retired=%v FIFO occurrences=%d", retired, occurrences)
	}
}

func TestUnknownAndDuplicateResponseIDsAreProtocolErrors(t *testing.T) {
	t.Run("unknown", func(t *testing.T) {
		f := newFakeConn("run", "conn")
		c := newTestClient(t, f)
		connectTestClient(t, c, f)
		done := c.Done()
		f.send(responseFrame("never-requested", &remotev1.Response_GetHost{GetHost: &remotev1.GetHostResponse{}}))
		select {
		case <-done:
		case <-time.After(time.Second):
			t.Fatal("unknown response did not close connection")
		}
		if !errors.Is(c.Err(), ErrProtocol) {
			t.Fatalf("unknown response error = %v", c.Err())
		}
	})
	t.Run("duplicate", func(t *testing.T) {
		f := newFakeConn("run", "conn")
		c := newTestClient(t, f)
		connectTestClient(t, c, f)
		result := make(chan error, 1)
		go func() { _, err := c.GetHost(context.Background(), "once", nil); result <- err }()
		_ = f.receive(t)
		response := responseFrame("once", &remotev1.Response_GetHost{GetHost: &remotev1.GetHostResponse{}})
		f.send(response)
		if err := <-result; err != nil {
			t.Fatal(err)
		}
		done := c.Done()
		f.send(response)
		select {
		case <-done:
		case <-time.After(time.Second):
			t.Fatal("duplicate response did not close connection")
		}
		if !errors.Is(c.Err(), ErrProtocol) {
			t.Fatalf("duplicate response error = %v", c.Err())
		}
	})
}

func TestV11ResponseAssociationMismatchIsProtocolError(t *testing.T) {
	tests := []struct {
		name    string
		request *remotev1.Request
		result  any
	}{
		{"unmanage", &remotev1.Request{RequestId: "unmanage", Request: &remotev1.Request_UnmanageCodex{UnmanageCodex: &remotev1.UnmanageCodexRequest{CodexId: "expected"}}}, &remotev1.Response_UnmanageCodex{UnmanageCodex: &remotev1.UnmanageCodexResponse{Codex: &remotev1.Codex{CodexId: "other"}}}},
		{"rename", &remotev1.Request{RequestId: "rename", Request: &remotev1.Request_RenameCodex{RenameCodex: &remotev1.RenameCodexRequest{CodexId: "expected", Title: "expected title"}}}, &remotev1.Response_RenameCodex{RenameCodex: &remotev1.RenameCodexResponse{Codex: &remotev1.Codex{CodexId: "expected", Title: "other title"}}}},
		{"forget", &remotev1.Request{RequestId: "forget", Request: &remotev1.Request_ForgetCodex{ForgetCodex: &remotev1.ForgetCodexRequest{CodexId: "expected"}}}, &remotev1.Response_ForgetCodex{ForgetCodex: &remotev1.ForgetCodexResponse{CodexId: "other"}}},
		{"get-workspace", &remotev1.Request{RequestId: "workspace", Request: &remotev1.Request_GetWorkspace{GetWorkspace: &remotev1.GetWorkspaceRequest{CodexId: "expected"}}}, &remotev1.Response_GetWorkspace{GetWorkspace: &remotev1.GetWorkspaceResponse{CodexId: "other"}}},
		{"list-workspace", &remotev1.Request{RequestId: "list", Request: &remotev1.Request_ListWorkspaceEntries{ListWorkspaceEntries: &remotev1.ListWorkspaceEntriesRequest{CodexId: "expected", RelativeDirectory: "src"}}}, &remotev1.Response_ListWorkspaceEntries{ListWorkspaceEntries: &remotev1.ListWorkspaceEntriesResponse{CodexId: "expected", RelativeDirectory: "other"}}},
		{"read-workspace", &remotev1.Request{RequestId: "read", Request: &remotev1.Request_ReadWorkspaceTextFile{ReadWorkspaceTextFile: &remotev1.ReadWorkspaceTextFileRequest{CodexId: "expected", RelativePath: "a.txt"}}}, &remotev1.Response_ReadWorkspaceTextFile{ReadWorkspaceTextFile: &remotev1.ReadWorkspaceTextFileResponse{Entry: &remotev1.WorkspaceEntry{RelativePath: "b.txt"}}}},
		{"write-workspace", &remotev1.Request{RequestId: "write", Request: &remotev1.Request_WriteWorkspaceTextFile{WriteWorkspaceTextFile: &remotev1.WriteWorkspaceTextFileRequest{CodexId: "expected", RelativePath: "a.txt"}}}, &remotev1.Response_WriteWorkspaceTextFile{WriteWorkspaceTextFile: &remotev1.WriteWorkspaceTextFileResponse{Entry: &remotev1.WorkspaceEntry{RelativePath: "b.txt"}}}},
		{"upload-workspace", &remotev1.Request{RequestId: "upload", Request: &remotev1.Request_UploadWorkspaceEntry{UploadWorkspaceEntry: &remotev1.UploadWorkspaceEntryRequest{CodexId: "expected", DestinationPath: "dest"}}}, &remotev1.Response_UploadWorkspaceEntry{UploadWorkspaceEntry: &remotev1.UploadWorkspaceEntryResponse{Entry: &remotev1.WorkspaceEntry{RelativePath: "other"}}}},
		{"download-workspace", &remotev1.Request{RequestId: "download", Request: &remotev1.Request_DownloadWorkspaceEntry{DownloadWorkspaceEntry: &remotev1.DownloadWorkspaceEntryRequest{CodexId: "expected", RelativePath: "a.zip"}}}, &remotev1.Response_DownloadWorkspaceEntry{DownloadWorkspaceEntry: &remotev1.DownloadWorkspaceEntryResponse{Entry: &remotev1.WorkspaceEntry{RelativePath: "b.zip"}}}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			f := newFakeConn("run", "conn")
			c := newTestClient(t, f)
			connectTestClient(t, c, f)
			result := make(chan error, 1)
			go func() { _, err := c.Do(context.Background(), tc.request); result <- err }()
			request := f.receive(t).GetRequest()
			if request == nil || request.GetRequestId() != tc.request.GetRequestId() {
				t.Fatalf("request = %+v", request)
			}
			f.send(responseFrame(tc.request.GetRequestId(), tc.result))
			if err := <-result; !errors.Is(err, ErrProtocol) {
				t.Fatalf("Do error = %v", err)
			}
			select {
			case <-c.Done():
			case <-time.After(time.Second):
				t.Fatal("connection did not close after response association mismatch")
			}
			if !errors.Is(c.Err(), ErrProtocol) {
				t.Fatalf("connection error = %v", c.Err())
			}
		})
	}
}

func TestManyConcurrentRequestsRaceSafe(t *testing.T) {
	f := newFakeConn("run", "conn")
	c := newTestClient(t, f)
	connectTestClient(t, c, f)
	defer c.Close()
	const n = 100
	errs := make(chan error, n)
	for i := 0; i < n; i++ {
		go func(i int) {
			v, err := c.GetHost(context.Background(), fmt.Sprintf("r-%03d", i), nil)
			if err == nil && (v.Host == nil || v.Host.Name != fmt.Sprint(i)) {
				err = fmt.Errorf("wrong response for %d: %+v", i, v)
			}
			errs <- err
		}(i)
	}
	requests := make(map[string]int, n)
	for len(requests) < n {
		req := f.receive(t).GetRequest()
		var i int
		if _, err := fmt.Sscanf(req.RequestId, "r-%03d", &i); err != nil {
			t.Fatal(err)
		}
		requests[req.RequestId] = i
	}
	for i := n - 1; i >= 0; i-- {
		id := fmt.Sprintf("r-%03d", i)
		f.send(responseFrame(id, &remotev1.Response_GetHost{GetHost: &remotev1.GetHostResponse{Host: &remotev1.HostInfo{Name: fmt.Sprint(i)}}}))
	}
	for i := 0; i < n; i++ {
		if err := <-errs; err != nil {
			t.Fatal(err)
		}
	}
}

func responseFrame(id string, result any) *remotev1.Frame {
	r := &remotev1.Response{RequestId: id, RespondedAtUnixMs: time.Now().UnixMilli()}
	switch result := result.(type) {
	case *remotev1.Response_GetHost:
		r.Result = result
	case *remotev1.Response_ListCodexes:
		r.Result = result
	case *remotev1.Response_StartTurn:
		r.Result = result
	case *remotev1.Response_WatchCodex:
		r.Result = result
	case *remotev1.Response_UnmanageCodex:
		r.Result = result
	case *remotev1.Response_RenameCodex:
		r.Result = result
	case *remotev1.Response_ForgetCodex:
		r.Result = result
	case *remotev1.Response_GetWorkspace:
		r.Result = result
	case *remotev1.Response_ListWorkspaceEntries:
		r.Result = result
	case *remotev1.Response_ReadWorkspaceTextFile:
		r.Result = result
	case *remotev1.Response_WriteWorkspaceTextFile:
		r.Result = result
	case *remotev1.Response_UploadWorkspaceEntry:
		r.Result = result
	case *remotev1.Response_DownloadWorkspaceEntry:
		r.Result = result
	case *remotev1.Response_Error:
		r.Result = result
	default:
		panic(fmt.Sprintf("unsupported response %T", result))
	}
	return &remotev1.Frame{Payload: &remotev1.Frame_Response{Response: r}}
}
