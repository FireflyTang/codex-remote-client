package cli

import (
	"bytes"
	"context"
	"errors"
	"io"
	"strings"
	"sync"
	"testing"
	"time"

	remotev1 "github.com/FireflyTang/codex-remote-client/protocol/gen/go/codex/remote/v1"
)

type fakeClient struct {
	mu         sync.Mutex
	requests   []*remotev1.Request
	events     chan *remotev1.Event
	done       chan struct{}
	views      map[string]*remotev1.CurrentView
	reconnects int
	doErr      error
	block      bool
}

type blockingReader struct {
	entered chan struct{}
	release chan struct{}
	once    sync.Once
}

func newBlockingReader() *blockingReader {
	return &blockingReader{entered: make(chan struct{}), release: make(chan struct{})}
}
func (r *blockingReader) Read([]byte) (int, error) {
	r.once.Do(func() { close(r.entered) })
	<-r.release
	return 0, io.EOF
}

type failingReader struct{ err error }

func (r failingReader) Read([]byte) (int, error) { return 0, r.err }

func newFakeClient() *fakeClient {
	return &fakeClient{events: make(chan *remotev1.Event, 8), done: make(chan struct{}), views: map[string]*remotev1.CurrentView{}}
}

func (f *fakeClient) Do(ctx context.Context, req *remotev1.Request) (*remotev1.Response, error) {
	f.mu.Lock()
	f.requests = append(f.requests, req)
	doErr, block := f.doErr, f.block
	f.mu.Unlock()
	if block {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	if doErr != nil {
		return nil, doErr
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	response := &remotev1.Response{RequestId: req.GetRequestId()}
	switch body := req.Request.(type) {
	case *remotev1.Request_WatchCodex:
		view := &remotev1.CurrentView{Codex: &remotev1.Codex{CodexId: body.WatchCodex.GetCodexId(), Status: remotev1.CodexStatus_CODEX_STATUS_IDLE}}
		f.views[body.WatchCodex.GetCodexId()] = view
		response.Result = &remotev1.Response_WatchCodex{WatchCodex: &remotev1.WatchCodexResponse{CodexId: body.WatchCodex.GetCodexId(), Mode: remotev1.WatchMode_WATCH_MODE_RESET, ResetView: view}}
	case *remotev1.Request_StartTurn:
		response.Result = &remotev1.Response_StartTurn{StartTurn: &remotev1.StartTurnResponse{TurnId: "turn-1"}}
	case *remotev1.Request_GetHost:
		response.Result = &remotev1.Response_GetHost{GetHost: &remotev1.GetHostResponse{Host: &remotev1.HostInfo{Name: "host", HostId: "h"}}}
	case *remotev1.Request_RespondUserInput:
		response.Result = &remotev1.Response_RespondUserInput{RespondUserInput: &remotev1.RespondUserInputResponse{Request: &remotev1.UserInputRequestState{UserInputRequestId: body.RespondUserInput.GetUserInputRequestId(), Resolved: true}}}
	default:
		response.Result = &remotev1.Response_GetHost{GetHost: &remotev1.GetHostResponse{Host: &remotev1.HostInfo{}}}
	}
	return response, nil
}

func TestJSONShellCloseCancelsInFlightRPCBeforeDeadline(t *testing.T) {
	fake := newFakeClient()
	fake.block = true
	var stdout, stderr bytes.Buffer
	r := &Runner{Client: fake, Deadline: time.Hour, Stdout: &stdout, Stderr: &stderr}
	done := make(chan error, 1)
	go func() {
		done <- r.Shell(context.Background(), strings.NewReader("{\"op\":\"rpc\",\"requestId\":\"blocked\",\"type\":\"getHost\",\"payload\":{}}\n{\"op\":\"close\"}\n"), true)
	}()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("shell close waited for RPC deadline")
	}
}

func TestShellContextCancellationDoesNotWaitForBlockedInput(t *testing.T) {
	for _, jsonMode := range []bool{false, true} {
		name := "human"
		if jsonMode {
			name = "json"
		}
		t.Run(name, func(t *testing.T) {
			fake := newFakeClient()
			reader := newBlockingReader()
			var stdout, stderr bytes.Buffer
			r := &Runner{Client: fake, Deadline: time.Hour, Stdout: &stdout, Stderr: &stderr}
			ctx, cancel := context.WithCancel(context.Background())
			done := make(chan error, 1)
			go func() { done <- r.Shell(ctx, reader, jsonMode) }()
			select {
			case <-reader.entered:
			case <-time.After(time.Second):
				t.Fatal("scanner never entered blocking reader")
			}
			cancel()
			select {
			case err := <-done:
				if err != nil {
					t.Fatal(err)
				}
			case <-time.After(250 * time.Millisecond):
				t.Fatal("shell waited for blocked reader after cancellation")
			}
			close(reader.release)
		})
	}
}

func TestShellPropagatesRealInputErrors(t *testing.T) {
	want := errors.New("stdin failed")
	for _, jsonMode := range []bool{false, true} {
		fake := newFakeClient()
		r := &Runner{Client: fake, Deadline: time.Second, Stdout: new(bytes.Buffer), Stderr: new(bytes.Buffer)}
		if err := r.Shell(context.Background(), failingReader{err: want}, jsonMode); !errors.Is(err, want) {
			t.Fatalf("json=%t err=%v", jsonMode, err)
		}
	}
}

func TestCallErrorAlwaysCarriesActualRequestID(t *testing.T) {
	fake := newFakeClient()
	fake.doErr = context.DeadlineExceeded
	r := &Runner{Client: fake, Deadline: time.Second, Stdout: new(bytes.Buffer), Stderr: new(bytes.Buffer)}
	req := &remotev1.Request{Request: &remotev1.Request_GetHost{GetHost: &remotev1.GetHostRequest{}}}
	if _, err := r.Call(context.Background(), req); err == nil || !strings.Contains(err.Error(), "request_id="+req.GetRequestId()) {
		t.Fatalf("request=%q err=%v", req.GetRequestId(), err)
	}
	req = &remotev1.Request{RequestId: "retry-1", Request: &remotev1.Request_GetHost{GetHost: &remotev1.GetHostRequest{}}}
	if _, err := r.Call(context.Background(), req); err == nil || !strings.Contains(err.Error(), "request_id=retry-1") {
		t.Fatalf("err=%v", err)
	}
}
func (f *fakeClient) Events() <-chan *remotev1.Event { return f.events }
func (f *fakeClient) Done() <-chan struct{}          { return f.done }
func (f *fakeClient) Err() error                     { return nil }
func (f *fakeClient) CurrentView(id string) (*remotev1.CurrentView, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	v, ok := f.views[id]
	return v, ok
}
func (f *fakeClient) IsWatching(id string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	_, ok := f.views[id]
	return ok
}
func (f *fakeClient) Reconnect(context.Context) error {
	f.mu.Lock()
	f.reconnects++
	f.mu.Unlock()
	return nil
}
func (f *fakeClient) ServerHello() *remotev1.ServerHello {
	return &remotev1.ServerHello{HostId: "h", HostRunId: "run"}
}
func (f *fakeClient) Close() error { return nil }

func TestHumanShellUseAndAskAutomaticallyWatchOnce(t *testing.T) {
	fake := newFakeClient()
	var stdout, stderr bytes.Buffer
	r := &Runner{Client: fake, Deadline: time.Second, Stdout: &stdout, Stderr: &stderr}
	if err := r.Shell(context.Background(), bytes.NewBufferString("use c1\nask hello world\nquit\n"), false); err != nil {
		t.Fatal(err)
	}
	fake.mu.Lock()
	defer fake.mu.Unlock()
	if len(fake.requests) != 2 {
		t.Fatalf("requests=%d, stderr=%s stdout=%s", len(fake.requests), stderr.String(), stdout.String())
	}
	if fake.requests[0].GetWatchCodex() == nil || fake.requests[1].GetStartTurn() == nil {
		t.Fatalf("unexpected requests: %T %T", fake.requests[0].Request, fake.requests[1].Request)
	}
}

func TestHumanAnswerValidatesOptionsAndMultiple(t *testing.T) {
	fake := newFakeClient()
	fake.views["c"] = &remotev1.CurrentView{PendingRequests: []*remotev1.PendingRequest{{Request: &remotev1.PendingRequest_UserInput{UserInput: &remotev1.UserInputRequestState{UserInputRequestId: "u", Questions: []*remotev1.UserInputQuestion{{QuestionId: "q", AllowsMultiple: true, Options: []*remotev1.UserInputOption{{OptionId: "a"}, {OptionId: "b"}}}, {QuestionId: "free", AllowsFreeForm: true}}}}}}}
	r := &Runner{Client: fake, Deadline: time.Second, Stdout: new(bytes.Buffer), Stderr: new(bytes.Buffer)}
	req, err := r.humanAnswer("c", "u q=a,b free:=hello")
	if err != nil {
		t.Fatal(err)
	}
	answers := req.GetRespondUserInput().GetAnswers()
	if len(answers) != 2 || len(answers[1].GetSelectedOptionIds()) != 2 {
		t.Fatalf("answers=%+v", answers)
	}
	if _, err := r.humanAnswer("c", "u q=missing"); err == nil {
		t.Fatal("expected option validation error")
	}
}

func TestHumanApprovalUsesExplicitCodexAndAllowedDecision(t *testing.T) {
	fake := newFakeClient()
	fake.views["right"] = &remotev1.CurrentView{PendingRequests: []*remotev1.PendingRequest{{
		Request: &remotev1.PendingRequest_Approval{Approval: &remotev1.Approval{
			ApprovalId:       "a",
			Status:           remotev1.ApprovalStatus_APPROVAL_STATUS_PENDING,
			AllowedDecisions: []remotev1.ApprovalDecision{remotev1.ApprovalDecision_APPROVAL_DECISION_DENY},
		}},
	}}}
	r := &Runner{Client: fake, Deadline: time.Second, Stdout: new(bytes.Buffer), Stderr: new(bytes.Buffer)}
	req, err := r.humanApproval("wrong", "right a deny")
	if err != nil {
		t.Fatal(err)
	}
	if req.GetRespondApproval().GetCodexId() != "right" {
		t.Fatalf("codex=%q", req.GetRespondApproval().GetCodexId())
	}
	if _, err := r.humanApproval("right", "a allow"); err == nil {
		t.Fatal("accepted disallowed decision")
	}
	fake.views["right"].PendingRequests[0].GetApproval().Status = remotev1.ApprovalStatus_APPROVAL_STATUS_DENIED
	if _, err := r.humanApproval("right", "a deny"); err == nil {
		t.Fatal("accepted resolved approval")
	}
}
