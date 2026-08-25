// Package client implements the stateful Codex Remote v1 client protocol.
package client

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"sort"
	"sync"
	"time"

	"github.com/FireflyTang/codex-remote-client/internal/state"
	"github.com/FireflyTang/codex-remote-client/internal/transport"
	remotev1 "github.com/FireflyTang/codex-remote-protocol/gen/go/codex/remote/v1"
	"github.com/coder/websocket"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
)

var (
	ErrNotConnected     = errors.New("client is not connected")
	ErrAlreadyConnected = errors.New("client is already connected")
	ErrDisconnected     = errors.New("connection was lost")
	ErrProtocol         = errors.New("protocol error")
	ErrRequestIDInUse   = errors.New("request_id is already in flight")
)

const retiredRequestLimit = 1024

type ConnectionState string

const (
	ConnectionDisconnected ConnectionState = "disconnected"
	ConnectionConnecting   ConnectionState = "connecting"
	ConnectionConnected    ConnectionState = "connected"
	ConnectionReconnecting ConnectionState = "reconnecting"
	ConnectionClosing      ConnectionState = "closing"
)

type ConnectionChange struct {
	State       ConnectionState
	Err         error
	ServerHello *remotev1.ServerHello
}

// DialFunc permits the CLI to compose either embedded tsnet transport or the
// explicit direct-loopback test seam without coupling protocol logic to it.
type DialFunc func(context.Context) (transport.Connection, error)

type Config struct {
	ClientID      string
	ClientRunID   string
	ClientName    string
	ClientVersion string
	Dial          DialFunc
	EventBuffer   int
	ChangeBuffer  int
}

type pendingCall struct {
	request  *remotev1.Request
	response chan responseResult
}

type responseResult struct {
	response *remotev1.Response
	err      error
}

type connectionRun struct {
	conn       transport.Connection
	ctx        context.Context
	cancel     context.CancelFunc
	done       chan struct{}
	finishOnce sync.Once
}

// Client multiplexes concurrent RPCs over one connection. It never retries
// side-effecting requests implicitly; the caller retains and may deliberately
// reuse the request_id after resolving an unknown outcome.
type Client struct {
	cfg   Config
	state *state.Store

	lifecycleMu        sync.Mutex
	mu                 sync.RWMutex
	run                *connectionRun
	hello              *remotev1.ServerHello
	status             ConnectionState
	lastErr            error
	pending            map[string]*pendingCall
	pingWait           map[uint64]chan *remotev1.Pong
	retired            map[string]*remotev1.Request
	retiredFIFO        []string
	foregroundCodexIDs []string

	writeMu sync.Mutex
	events  chan *remotev1.Event
	changes chan ConnectionChange
}

func New(cfg Config) (*Client, error) {
	if cfg.Dial == nil {
		return nil, errors.New("client Dial function is required")
	}
	if cfg.ClientID == "" || cfg.ClientRunID == "" {
		return nil, errors.New("client_id and client_run_id are required")
	}
	if cfg.EventBuffer <= 0 {
		cfg.EventBuffer = 256
	}
	if cfg.ChangeBuffer <= 0 {
		cfg.ChangeBuffer = 16
	}
	return &Client{
		cfg:      cfg,
		state:    state.NewStore(),
		status:   ConnectionDisconnected,
		pending:  make(map[string]*pendingCall),
		pingWait: make(map[uint64]chan *remotev1.Pong),
		retired:  make(map[string]*remotev1.Request),
		events:   make(chan *remotev1.Event, cfg.EventBuffer),
		changes:  make(chan ConnectionChange, cfg.ChangeBuffer),
	}, nil
}

func (c *Client) Connect(ctx context.Context) error {
	c.lifecycleMu.Lock()
	defer c.lifecycleMu.Unlock()
	return c.connect(ctx)
}

func (c *Client) connect(ctx context.Context) error {
	c.mu.Lock()
	if c.run != nil {
		c.mu.Unlock()
		return ErrAlreadyConnected
	}
	c.status, c.lastErr = ConnectionConnecting, nil
	c.mu.Unlock()
	c.publishChange(ConnectionChange{State: ConnectionConnecting})

	conn, err := c.cfg.Dial(ctx)
	if err != nil {
		c.setDisconnected(nil, fmt.Errorf("connect transport: %w", err))
		return fmt.Errorf("connect transport: %w", err)
	}
	hello, err := c.handshake(ctx, conn)
	if err != nil {
		_ = conn.Close(websocket.StatusProtocolError, "protocol handshake failed")
		c.setDisconnected(nil, err)
		return err
	}
	runCtx, cancel := context.WithCancel(context.Background())
	run := &connectionRun{conn: conn, ctx: runCtx, cancel: cancel, done: make(chan struct{})}
	c.mu.Lock()
	if c.run != nil {
		c.mu.Unlock()
		cancel()
		_ = conn.Close(websocket.StatusNormalClosure, "superseded connection")
		return ErrAlreadyConnected
	}
	c.run, c.hello, c.status, c.lastErr = run, hello, ConnectionConnected, nil
	c.mu.Unlock()
	c.publishChange(ConnectionChange{State: ConnectionConnected, ServerHello: cloneHello(hello)})
	go c.readLoop(run, hello)
	return nil
}

// Reconnect is explicit. It fails all outstanding RPCs, creates a new
// connection, and re-watches only successful watches using paired cursors.
func (c *Client) Reconnect(ctx context.Context) error {
	c.lifecycleMu.Lock()
	defer c.lifecycleMu.Unlock()
	watched := c.state.WatchedCodexes()
	c.mu.Lock()
	c.status = ConnectionReconnecting
	old := c.run
	c.mu.Unlock()
	c.publishChange(ConnectionChange{State: ConnectionReconnecting})
	if old != nil {
		c.finishRun(old, ErrDisconnected)
		_ = old.conn.Close(websocket.StatusNormalClosure, "client reconnecting")
	}
	if err := c.connect(ctx); err != nil {
		return err
	}
	for _, codexID := range watched {
		req := c.state.WatchRequest(codexID)
		if _, err := c.WatchCodex(ctx, newRequestID("rewatch"), req); err != nil {
			_ = c.close()
			return fmt.Errorf("restore watch %q: %w", codexID, err)
		}
	}
	return nil
}

func (c *Client) handshake(ctx context.Context, conn transport.Connection) (*remotev1.ServerHello, error) {
	hello := &remotev1.ClientHello{
		ClientId: c.cfg.ClientID, ClientRunId: c.cfg.ClientRunID,
		ClientName: c.cfg.ClientName, ClientVersion: c.cfg.ClientVersion,
		ProtocolVersion: &remotev1.ProtocolVersion{Major: 1, Minor: 1, Patch: 2},
	}
	if err := writeRaw(ctx, conn, &remotev1.Frame{Payload: &remotev1.Frame_ClientHello{ClientHello: hello}}, 0); err != nil {
		return nil, fmt.Errorf("send ClientHello: %w", err)
	}
	typ, raw, err := conn.Read(ctx)
	if err != nil {
		return nil, fmt.Errorf("read ServerHello: %w", err)
	}
	if typ != websocket.MessageText {
		return nil, fmt.Errorf("%w: ServerHello must be a text message", ErrProtocol)
	}
	if err := validateCanonicalFrameJSON(raw); err != nil {
		return nil, fmt.Errorf("%w: decode ServerHello: %v", ErrProtocol, err)
	}
	frame := new(remotev1.Frame)
	if err := (protojson.UnmarshalOptions{DiscardUnknown: false}).Unmarshal(raw, frame); err != nil {
		return nil, fmt.Errorf("%w: decode ServerHello: %v", ErrProtocol, err)
	}
	server := frame.GetServerHello()
	if server == nil || server.ConnectionId == "" || server.HostId == "" || server.HostRunId == "" || server.ProtocolVersion == nil || server.Runtime == nil || server.Capabilities == nil {
		return nil, fmt.Errorf("%w: first Host frame is not a complete ServerHello", ErrProtocol)
	}
	if server.ProtocolVersion.Major != 1 || server.ProtocolVersion.Minor != 1 || server.ProtocolVersion.Patch != 2 {
		return nil, fmt.Errorf("%w: Host protocol is %d.%d.%d, require 1.1.2", ErrProtocol, server.ProtocolVersion.Major, server.ProtocolVersion.Minor, server.ProtocolVersion.Patch)
	}
	if server.HeartbeatIntervalMs == 0 || server.ConnectionTimeoutMs == 0 || server.MaxFrameBytes == 0 {
		return nil, fmt.Errorf("%w: ServerHello timing and frame limits must be nonzero", ErrProtocol)
	}
	if server.ConnectionTimeoutMs <= server.HeartbeatIntervalMs {
		return nil, fmt.Errorf("%w: connection_timeout_ms must exceed heartbeat_interval_ms", ErrProtocol)
	}
	if workspace := server.Capabilities.GetWorkspace(); workspace != nil && (workspace.GetMaxTextFileBytes() == 0 || workspace.GetMaxInlineUploadBytes() == 0 || workspace.GetMaxInlineDownloadBytes() == 0 || workspace.GetMaxArchiveExpandedBytes() == 0 || workspace.GetMaxArchiveEntryCount() == 0) {
		return nil, fmt.Errorf("%w: workspace capability limits must all be nonzero", ErrProtocol)
	}
	return proto.Clone(server).(*remotev1.ServerHello), nil
}

func (c *Client) readLoop(run *connectionRun, hello *remotev1.ServerHello) {
	for {
		typ, raw, err := run.conn.Read(run.ctx)
		if err != nil {
			if run.ctx.Err() != nil {
				err = ErrDisconnected
			} else {
				err = fmt.Errorf("read Host frame: %w", err)
			}
			c.finishRun(run, err)
			return
		}
		// A WebSocket implementation is allowed to return a frame concurrently
		// with cancellation. Once Reconnect replaces this generation, that frame
		// must not be dispatched into the new generation's global maps or state.
		if !c.isCurrentRun(run) {
			return
		}
		if typ != websocket.MessageText {
			c.failProtocol(run, "Host sent a binary WebSocket message")
			return
		}
		if hello.MaxFrameBytes > 0 && uint64(len(raw)) > hello.MaxFrameBytes {
			c.failProtocol(run, "Host frame exceeds advertised max_frame_bytes")
			return
		}
		frame := new(remotev1.Frame)
		if err := validateCanonicalFrameJSON(raw); err != nil {
			c.failProtocol(run, "Host sent non-canonical ProtoJSON Frame: "+err.Error())
			return
		}
		if err := (protojson.UnmarshalOptions{DiscardUnknown: false}).Unmarshal(raw, frame); err != nil || frame.Payload == nil {
			c.failProtocol(run, "Host sent invalid ProtoJSON Frame")
			return
		}
		if !c.isCurrentRun(run) {
			return
		}
		switch body := frame.Payload.(type) {
		case *remotev1.Frame_Response:
			if body.Response == nil || body.Response.RequestId == "" || body.Response.Result == nil {
				c.failProtocol(run, "Host sent incomplete response")
				return
			}
			current, err := c.receiveResponse(run, body.Response, hello.HostRunId)
			if !current {
				return
			}
			if err != nil {
				c.failProtocol(run, err.Error())
				return
			}
		case *remotev1.Frame_Event:
			event, current, err := c.applyEvent(run, body.Event, hello.HostRunId)
			if !current {
				return
			}
			if err != nil {
				c.failProtocol(run, "apply Event: "+err.Error())
				return
			}
			select {
			case c.events <- event:
			case <-run.ctx.Done():
				c.finishRun(run, ErrDisconnected)
				return
			}
		case *remotev1.Frame_Ping:
			if body.Ping == nil {
				c.failProtocol(run, "Host sent empty Ping")
				return
			}
			pong := &remotev1.Pong{Nonce: body.Ping.Nonce, PingSentAtUnixMs: body.Ping.SentAtUnixMs, PongSentAtUnixMs: time.Now().UnixMilli(), ForegroundCodexIds: c.ForegroundCodexIDs()}
			if err := c.writeFrame(run, &remotev1.Frame{Payload: &remotev1.Frame_Pong{Pong: pong}}); err != nil {
				c.finishRun(run, fmt.Errorf("send Pong: %w", err))
				return
			}
		case *remotev1.Frame_Pong:
			if body.Pong == nil {
				c.failProtocol(run, "Host sent empty Pong")
				return
			}
			if !c.receivePong(run, body.Pong) {
				return
			}
		case *remotev1.Frame_Close:
			if body.Close == nil {
				c.failProtocol(run, "Host sent empty Close")
				return
			}
			c.finishRun(run, &RemoteCloseError{Close: cloneClose(body.Close)})
			_ = run.conn.Close(websocket.StatusNormalClosure, "remote protocol close")
			return
		default:
			c.failProtocol(run, "Host sent a client-only or duplicate handshake frame")
			return
		}
	}
}

func (c *Client) isCurrentRun(run *connectionRun) bool {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return run != nil && c.run == run && c.status == ConnectionConnected && run.ctx.Err() == nil
}

func (c *Client) receiveResponse(run *connectionRun, resp *remotev1.Response, hostRunID string) (bool, error) {
	c.mu.Lock()
	if c.run != run || c.status != ConnectionConnected || run.ctx.Err() != nil {
		c.mu.Unlock()
		return false, nil
	}
	pending := c.pending[resp.RequestId]
	retiredRequest := c.retired[resp.RequestId]
	if pending != nil {
		delete(c.pending, resp.RequestId)
	} else if retiredRequest != nil {
		c.removeRetiredLocked(resp.RequestId)
	}
	c.mu.Unlock()
	if pending == nil {
		if retiredRequest != nil {
			if resp.GetError() == nil && !responseMatches(retiredRequest, resp) {
				return true, fmt.Errorf("%w: late response payload does not match retired request %q", ErrProtocol, resp.RequestId)
			}
			return true, nil // one known request whose caller stopped waiting
		}
		return true, fmt.Errorf("%w: Host response has unknown or duplicate request_id %q", ErrProtocol, resp.RequestId)
	}
	c.mu.RLock()
	if c.run != run || c.status != ConnectionConnected || run.ctx.Err() != nil {
		c.mu.RUnlock()
		return false, nil
	}
	if err := c.applyResponseState(pending.request, resp, hostRunID); err != nil {
		c.mu.RUnlock()
		pending.response <- responseResult{err: err}
		return true, err
	}
	c.mu.RUnlock()
	pending.response <- responseResult{response: proto.Clone(resp).(*remotev1.Response)}
	return true, nil
}

func (c *Client) applyEvent(run *connectionRun, event *remotev1.Event, hostRunID string) (*remotev1.Event, bool, error) {
	c.mu.RLock()
	if c.run != run || c.status != ConnectionConnected || run.ctx.Err() != nil {
		c.mu.RUnlock()
		return nil, false, nil
	}
	if err := c.state.Apply(event, hostRunID); err != nil {
		c.mu.RUnlock()
		return nil, true, err
	}
	cloned := proto.Clone(event).(*remotev1.Event)
	c.mu.RUnlock()
	if event.GetCodexForgotten() != nil {
		c.removeForegroundCodexID(event.GetCodexId())
	}
	return cloned, true, nil
}

func (c *Client) applyResponseState(req *remotev1.Request, resp *remotev1.Response, hostRunID string) error {
	if resp.GetError() != nil {
		return nil
	}
	if !responseMatches(req, resp) {
		return fmt.Errorf("%w: response payload does not match request %q", ErrProtocol, req.RequestId)
	}
	switch body := req.Request.(type) {
	case *remotev1.Request_WatchCodex:
		watch := resp.GetWatchCodex()
		if watch == nil {
			return fmt.Errorf("%w: WatchCodex response payload mismatch", ErrProtocol)
		}
		if body.WatchCodex == nil || watch.CodexId != body.WatchCodex.CodexId {
			return fmt.Errorf("%w: WatchCodex response has a different codex_id", ErrProtocol)
		}
		return c.state.AcceptWatch(watch, body.WatchCodex, hostRunID)
	case *remotev1.Request_UnwatchCodex:
		if resp.GetUnwatchCodex() == nil {
			return fmt.Errorf("%w: UnwatchCodex response payload mismatch", ErrProtocol)
		}
		if body.UnwatchCodex == nil {
			return fmt.Errorf("%w: local UnwatchCodex request payload is empty", ErrProtocol)
		}
		if resp.GetUnwatchCodex().CodexId != body.UnwatchCodex.CodexId {
			return fmt.Errorf("%w: UnwatchCodex response has a different codex_id", ErrProtocol)
		}
		c.state.Unwatch(body.UnwatchCodex.CodexId)
	case *remotev1.Request_UnmanageCodex:
		if body.UnmanageCodex == nil || resp.GetUnmanageCodex().GetCodex().GetCodexId() != body.UnmanageCodex.GetCodexId() {
			return responseAssociationMismatch("UnmanageCodex")
		}
	case *remotev1.Request_RenameCodex:
		if body.RenameCodex == nil || resp.GetRenameCodex().GetCodex().GetCodexId() != body.RenameCodex.GetCodexId() || resp.GetRenameCodex().GetCodex().GetTitle() != body.RenameCodex.GetTitle() {
			return responseAssociationMismatch("RenameCodex")
		}
	case *remotev1.Request_ForgetCodex:
		if body.ForgetCodex == nil || resp.GetForgetCodex().GetCodexId() != body.ForgetCodex.GetCodexId() {
			return responseAssociationMismatch("ForgetCodex")
		}
	case *remotev1.Request_GetWorkspace:
		if body.GetWorkspace == nil || resp.GetGetWorkspace().GetCodexId() != body.GetWorkspace.GetCodexId() {
			return responseAssociationMismatch("GetWorkspace")
		}
	case *remotev1.Request_ListWorkspaceEntries:
		if body.ListWorkspaceEntries == nil || resp.GetListWorkspaceEntries().GetCodexId() != body.ListWorkspaceEntries.GetCodexId() || resp.GetListWorkspaceEntries().GetRelativeDirectory() != body.ListWorkspaceEntries.GetRelativeDirectory() {
			return responseAssociationMismatch("ListWorkspaceEntries")
		}
	case *remotev1.Request_ReadWorkspaceTextFile:
		if body.ReadWorkspaceTextFile == nil || resp.GetReadWorkspaceTextFile().GetEntry().GetRelativePath() != body.ReadWorkspaceTextFile.GetRelativePath() {
			return responseAssociationMismatch("ReadWorkspaceTextFile")
		}
	case *remotev1.Request_WriteWorkspaceTextFile:
		if body.WriteWorkspaceTextFile == nil || resp.GetWriteWorkspaceTextFile().GetEntry().GetRelativePath() != body.WriteWorkspaceTextFile.GetRelativePath() {
			return responseAssociationMismatch("WriteWorkspaceTextFile")
		}
	case *remotev1.Request_UploadWorkspaceEntry:
		if body.UploadWorkspaceEntry == nil || resp.GetUploadWorkspaceEntry().GetEntry().GetRelativePath() != body.UploadWorkspaceEntry.GetDestinationPath() {
			return responseAssociationMismatch("UploadWorkspaceEntry")
		}
	case *remotev1.Request_DownloadWorkspaceEntry:
		if body.DownloadWorkspaceEntry == nil || resp.GetDownloadWorkspaceEntry().GetEntry().GetRelativePath() != body.DownloadWorkspaceEntry.GetRelativePath() {
			return responseAssociationMismatch("DownloadWorkspaceEntry")
		}
	}
	return nil
}

func responseAssociationMismatch(operation string) error {
	return fmt.Errorf("%w: %s response does not match request Codex or workspace path", ErrProtocol, operation)
}

func responseMatches(req *remotev1.Request, resp *remotev1.Response) bool {
	if req == nil || resp == nil {
		return false
	}
	switch req.Request.(type) {
	case *remotev1.Request_GetHost:
		return resp.GetGetHost() != nil
	case *remotev1.Request_ListDirectories:
		return resp.GetListDirectories() != nil
	case *remotev1.Request_ListSessionCandidates:
		return resp.GetListSessionCandidates() != nil
	case *remotev1.Request_ListCodexes:
		return resp.GetListCodexes() != nil
	case *remotev1.Request_CreateCodex:
		return resp.GetCreateCodex() != nil
	case *remotev1.Request_ImportSession:
		return resp.GetImportSession() != nil
	case *remotev1.Request_WatchCodex:
		return resp.GetWatchCodex() != nil
	case *remotev1.Request_UnwatchCodex:
		return resp.GetUnwatchCodex() != nil
	case *remotev1.Request_ListHistory:
		return resp.GetListHistory() != nil
	case *remotev1.Request_StartTurn:
		return resp.GetStartTurn() != nil
	case *remotev1.Request_InterruptTurn:
		return resp.GetInterruptTurn() != nil
	case *remotev1.Request_RespondApproval:
		return resp.GetRespondApproval() != nil
	case *remotev1.Request_RespondUserInput:
		return resp.GetRespondUserInput() != nil
	case *remotev1.Request_UnmanageCodex:
		return resp.GetUnmanageCodex() != nil
	case *remotev1.Request_RenameCodex:
		return resp.GetRenameCodex() != nil
	case *remotev1.Request_ForgetCodex:
		return resp.GetForgetCodex() != nil
	case *remotev1.Request_GetWorkspace:
		return resp.GetGetWorkspace() != nil
	case *remotev1.Request_ListWorkspaceEntries:
		return resp.GetListWorkspaceEntries() != nil
	case *remotev1.Request_ReadWorkspaceTextFile:
		return resp.GetReadWorkspaceTextFile() != nil
	case *remotev1.Request_WriteWorkspaceTextFile:
		return resp.GetWriteWorkspaceTextFile() != nil
	case *remotev1.Request_UploadWorkspaceEntry:
		return resp.GetUploadWorkspaceEntry() != nil
	case *remotev1.Request_DownloadWorkspaceEntry:
		return resp.GetDownloadWorkspaceEntry() != nil
	default:
		return false
	}
}

func (c *Client) receivePong(run *connectionRun, pong *remotev1.Pong) bool {
	if pong == nil {
		return true
	}
	c.mu.Lock()
	if c.run != run || c.status != ConnectionConnected || run.ctx.Err() != nil {
		c.mu.Unlock()
		return false
	}
	wait := c.pingWait[pong.Nonce]
	if wait != nil {
		delete(c.pingWait, pong.Nonce)
	}
	c.mu.Unlock()
	if wait != nil {
		wait <- proto.Clone(pong).(*remotev1.Pong)
	}
	return true
}

func (c *Client) failProtocol(run *connectionRun, message string) {
	err := fmt.Errorf("%w: %s", ErrProtocol, message)
	closeFrame := &remotev1.Frame{Payload: &remotev1.Frame_Close{Close: &remotev1.Close{Code: remotev1.CloseCode_CLOSE_CODE_INTERNAL_PROTOCOL_ERROR, Message: message, ReconnectAllowed: true}}}
	_ = c.writeFrame(run, closeFrame)
	c.finishRun(run, err)
	_ = run.conn.Close(websocket.StatusProtocolError, message)
}

func (c *Client) finishRun(run *connectionRun, err error) {
	if run == nil {
		return
	}
	run.finishOnce.Do(func() {
		run.cancel()
		close(run.done)
		c.setDisconnected(run, err)
	})
}

func (c *Client) setDisconnected(run *connectionRun, err error) {
	c.mu.Lock()
	if run != nil && c.run != run {
		c.mu.Unlock()
		return
	}
	c.run, c.hello, c.status, c.lastErr = nil, nil, ConnectionDisconnected, err
	pending := c.pending
	c.pending = make(map[string]*pendingCall)
	pings := c.pingWait
	c.pingWait = make(map[uint64]chan *remotev1.Pong)
	c.retired = make(map[string]*remotev1.Request)
	c.retiredFIFO = nil
	c.mu.Unlock()
	for _, call := range pending {
		call.response <- responseResult{err: fmt.Errorf("%w: %v", ErrDisconnected, err)}
	}
	for _, wait := range pings {
		close(wait)
	}
	c.publishChange(ConnectionChange{State: ConnectionDisconnected, Err: err})
}

func (c *Client) Do(ctx context.Context, request *remotev1.Request) (*remotev1.Response, error) {
	if request == nil || request.RequestId == "" || request.Request == nil {
		return nil, errors.New("request_id and request payload are required")
	}
	req := proto.Clone(request).(*remotev1.Request)
	if req.SentAtUnixMs == 0 {
		req.SentAtUnixMs = time.Now().UnixMilli()
	}
	if req.DeadlineUnixMs == 0 {
		if deadline, ok := ctx.Deadline(); ok {
			req.DeadlineUnixMs = deadline.UnixMilli()
		}
	}
	call := &pendingCall{request: req, response: make(chan responseResult, 1)}
	c.mu.Lock()
	run := c.run
	if run == nil || c.status != ConnectionConnected {
		c.mu.Unlock()
		return nil, ErrNotConnected
	}
	if _, exists := c.pending[req.RequestId]; exists {
		c.mu.Unlock()
		return nil, fmt.Errorf("%w: %s", ErrRequestIDInUse, req.RequestId)
	}
	if _, exists := c.retired[req.RequestId]; exists {
		c.mu.Unlock()
		return nil, fmt.Errorf("%w: %s is awaiting a late response", ErrRequestIDInUse, req.RequestId)
	}
	c.pending[req.RequestId] = call
	c.mu.Unlock()

	if err := c.writeFrame(run, &remotev1.Frame{Payload: &remotev1.Frame_Request{Request: req}}); err != nil {
		c.removePending(req.RequestId, call)
		c.finishRun(run, fmt.Errorf("send request %q: %w", req.RequestId, err))
		return nil, fmt.Errorf("send request %q: %w", req.RequestId, err)
	}
	select {
	case result := <-call.response:
		return result.response, result.err
	case <-ctx.Done():
		c.retirePending(req.RequestId, call)
		return nil, ctx.Err()
	case <-run.done:
		// finishRun normally delivers the more descriptive error first.
		select {
		case result := <-call.response:
			return result.response, result.err
		default:
			return nil, ErrDisconnected
		}
	}
}

func (c *Client) removePending(id string, expected *pendingCall) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.pending[id] == expected {
		delete(c.pending, id)
	}
}

func (c *Client) retirePending(id string, expected *pendingCall) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.pending[id] != expected {
		return
	}
	delete(c.pending, id)
	c.removeRetiredLocked(id)
	c.retired[id] = proto.Clone(expected.request).(*remotev1.Request)
	c.retiredFIFO = append(c.retiredFIFO, id)
	for len(c.retired) > retiredRequestLimit && len(c.retiredFIFO) > 0 {
		oldest := c.retiredFIFO[0]
		c.retiredFIFO = c.retiredFIFO[1:]
		delete(c.retired, oldest)
	}
}

func (c *Client) removeRetiredLocked(id string) {
	delete(c.retired, id)
	kept := c.retiredFIFO[:0]
	for _, queued := range c.retiredFIFO {
		if queued != id {
			kept = append(kept, queued)
		}
	}
	c.retiredFIFO = kept
}

func (c *Client) writeFrame(run *connectionRun, frame *remotev1.Frame) error {
	if run == nil {
		return ErrNotConnected
	}
	c.mu.RLock()
	hello := c.hello
	current := c.run == run
	c.mu.RUnlock()
	if !current {
		return ErrDisconnected
	}
	var max uint64
	if hello != nil {
		max = hello.MaxFrameBytes
	}
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	return writeRaw(run.ctx, run.conn, frame, max)
}

func writeRaw(ctx context.Context, conn transport.Connection, frame *remotev1.Frame, max uint64) error {
	raw, err := protojson.MarshalOptions{}.Marshal(frame)
	if err != nil {
		return err
	}
	if max > 0 && uint64(len(raw)) > max {
		return fmt.Errorf("encoded frame is %d bytes, Host maximum is %d", len(raw), max)
	}
	return conn.Write(ctx, websocket.MessageText, raw)
}

func (c *Client) Ping(ctx context.Context, nonce uint64) (*remotev1.Pong, error) {
	wait := make(chan *remotev1.Pong, 1)
	c.mu.Lock()
	run := c.run
	if run == nil || c.status != ConnectionConnected {
		c.mu.Unlock()
		return nil, ErrNotConnected
	}
	if _, exists := c.pingWait[nonce]; exists {
		c.mu.Unlock()
		return nil, fmt.Errorf("ping nonce %d is already in flight", nonce)
	}
	c.pingWait[nonce] = wait
	c.mu.Unlock()
	ping := &remotev1.Ping{Nonce: nonce, SentAtUnixMs: time.Now().UnixMilli()}
	if err := c.writeFrame(run, &remotev1.Frame{Payload: &remotev1.Frame_Ping{Ping: ping}}); err != nil {
		c.removePing(nonce, wait)
		return nil, err
	}
	select {
	case pong, ok := <-wait:
		if !ok {
			return nil, ErrDisconnected
		}
		return pong, nil
	case <-ctx.Done():
		c.removePing(nonce, wait)
		return nil, ctx.Err()
	case <-run.done:
		return nil, ErrDisconnected
	}
}

func (c *Client) removePing(nonce uint64, expected chan *remotev1.Pong) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.pingWait[nonce] == expected {
		delete(c.pingWait, nonce)
	}
}

func (c *Client) Close() error {
	c.lifecycleMu.Lock()
	defer c.lifecycleMu.Unlock()
	return c.close()
}

func (c *Client) close() error {
	c.mu.Lock()
	run := c.run
	if run == nil {
		c.mu.Unlock()
		return nil
	}
	c.status = ConnectionClosing
	c.mu.Unlock()
	c.publishChange(ConnectionChange{State: ConnectionClosing})
	_ = c.writeFrame(run, &remotev1.Frame{Payload: &remotev1.Frame_Close{Close: &remotev1.Close{Code: remotev1.CloseCode_CLOSE_CODE_NORMAL, Message: "client closing"}}})
	c.finishRun(run, nil)
	return run.conn.Close(websocket.StatusNormalClosure, "client closing")
}

func (c *Client) ServerHello() *remotev1.ServerHello {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return cloneHello(c.hello)
}

// SetForegroundCodexIDs supplies the Codexes currently visible to the user.
// The next automatic Pong renews leases only for these known managed Codexes.
func (c *Client) SetForegroundCodexIDs(ids []string) {
	unique := make(map[string]struct{}, len(ids))
	for _, id := range ids {
		if id != "" {
			unique[id] = struct{}{}
		}
	}
	ordered := make([]string, 0, len(unique))
	for id := range unique {
		ordered = append(ordered, id)
	}
	sort.Strings(ordered)
	c.mu.Lock()
	c.foregroundCodexIDs = ordered
	c.mu.Unlock()
}

func (c *Client) removeForegroundCodexID(id string) {
	if id == "" {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	filtered := c.foregroundCodexIDs[:0]
	for _, current := range c.foregroundCodexIDs {
		if current != id {
			filtered = append(filtered, current)
		}
	}
	c.foregroundCodexIDs = filtered
}

func (c *Client) ForegroundCodexIDs() []string {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return append([]string(nil), c.foregroundCodexIDs...)
}

func (c *Client) Status() (ConnectionState, error) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.status, c.lastErr
}

func (c *Client) Events() <-chan *remotev1.Event   { return c.events }
func (c *Client) Changes() <-chan ConnectionChange { return c.changes }

// Done returns the current connection generation's completion signal. Call it
// again after Reconnect to observe the replacement connection.
func (c *Client) Done() <-chan struct{} {
	c.mu.RLock()
	defer c.mu.RUnlock()
	if c.run != nil {
		return c.run.done
	}
	done := make(chan struct{})
	close(done)
	return done
}

func (c *Client) Err() error {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.lastErr
}

func (c *Client) CurrentView(codexID string) (*remotev1.CurrentView, bool) {
	return c.state.CurrentView(codexID)
}

func (c *Client) IsWatching(codexID string) bool { return c.state.IsWatching(codexID) }

func (c *Client) publishChange(change ConnectionChange) {
	if change.ServerHello != nil {
		change.ServerHello = cloneHello(change.ServerHello)
	}
	select {
	case c.changes <- change:
	default:
		// Status() is authoritative; changes are a bounded edge notification.
	}
}

type RemoteCloseError struct{ Close *remotev1.Close }

func (e *RemoteCloseError) Error() string {
	if e == nil || e.Close == nil {
		return "Host closed the protocol connection"
	}
	msg := e.Close.Message
	if msg == "" {
		msg = e.Close.Code.String()
	}
	if e.Close.RetryAfterMs > 0 {
		return fmt.Sprintf("Host closed connection: %s (retry after %d ms)", msg, e.Close.RetryAfterMs)
	}
	return "Host closed connection: " + msg
}

type RPCError struct{ Detail *remotev1.Error }

func (e *RPCError) Error() string {
	if e == nil || e.Detail == nil {
		return "Host RPC failed"
	}
	if e.Detail.RetryAfterMs > 0 {
		return fmt.Sprintf("Host RPC failed (%s): %s (retry after %d ms)", e.Detail.Code, e.Detail.Message, e.Detail.RetryAfterMs)
	}
	return fmt.Sprintf("Host RPC failed (%s): %s", e.Detail.Code, e.Detail.Message)
}

func responseError(resp *remotev1.Response) error {
	if resp == nil {
		return fmt.Errorf("%w: empty response", ErrProtocol)
	}
	if detail := resp.GetError(); detail != nil {
		return &RPCError{Detail: proto.Clone(detail).(*remotev1.Error)}
	}
	return nil
}

func cloneHello(v *remotev1.ServerHello) *remotev1.ServerHello {
	if v == nil {
		return nil
	}
	return proto.Clone(v).(*remotev1.ServerHello)
}

func cloneClose(v *remotev1.Close) *remotev1.Close {
	if v == nil {
		return nil
	}
	return proto.Clone(v).(*remotev1.Close)
}

func newRequestID(prefix string) string {
	var b [12]byte
	if _, err := rand.Read(b[:]); err != nil {
		return fmt.Sprintf("%s-%d", prefix, time.Now().UnixNano())
	}
	return prefix + "-" + hex.EncodeToString(b[:])
}
