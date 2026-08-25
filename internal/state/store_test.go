package state

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	remotev1 "github.com/FireflyTang/codex-remote-protocol/gen/go/codex/remote/v1"
)

func TestWatchCursorPairingResetAndResume(t *testing.T) {
	s := NewStore()
	initial := s.WatchRequest("c")
	if initial.AfterEventSeq != nil || initial.AfterHostRunId != "" {
		t.Fatalf("initial watch leaked an unpaired cursor: %+v", initial)
	}
	view := &remotev1.CurrentView{Codex: &remotev1.Codex{CodexId: "c", Title: "before"}, HeadEventSeq: 7}
	initialReq := &remotev1.WatchCodexRequest{CodexId: "c"}
	if err := s.AcceptWatch(&remotev1.WatchCodexResponse{CodexId: "c", Mode: remotev1.WatchMode_WATCH_MODE_RESET, HeadEventSeq: 7, ResetView: view, ResetReason: remotev1.WatchResetReason_WATCH_RESET_REASON_INITIAL_WATCH}, initialReq, "run-1"); err != nil {
		t.Fatal(err)
	}
	view.Codex.Title = "mutated"
	replay := s.WatchRequest("c")
	if replay.AfterEventSeq == nil || *replay.AfterEventSeq != 7 || replay.AfterHostRunId != "run-1" {
		t.Fatalf("paired replay cursor = %+v", replay)
	}
	if err := s.AcceptWatch(&remotev1.WatchCodexResponse{CodexId: "c", Mode: remotev1.WatchMode_WATCH_MODE_RESUMED, HeadEventSeq: 12, ReplayFromEventSeq: 8}, replay, "run-1"); err != nil {
		t.Fatal(err)
	}
	if !s.IsWatching("c") {
		t.Fatal("successful watch not observable")
	}
	if err := s.AcceptWatch(&remotev1.WatchCodexResponse{CodexId: "c", Mode: remotev1.WatchMode_WATCH_MODE_RESUMED, HeadEventSeq: 7, ReplayFromEventSeq: 8}, replay, "run-2"); !errors.Is(err, ErrInvalidEvent) {
		t.Fatalf("cross-run resume error = %v", err)
	}
	got, _ := s.CurrentView("c")
	if got.Codex.Title != "before" || got.HeadEventSeq != 7 {
		t.Fatalf("snapshot alias or head mismatch: %+v", got)
	}
	s.Unwatch("c")
	if s.IsWatching("c") {
		t.Fatal("unwatch did not clear watch membership")
	}
	if _, ok := s.CurrentView("c"); !ok {
		t.Fatal("unwatch should retain the last diagnostic snapshot")
	}
}

func TestCodexForgottenRemovesWatchedState(t *testing.T) {
	s := resetStore(t, 4)
	if err := s.Apply(event(5, &remotev1.Event_CodexForgotten{CodexForgotten: &remotev1.CodexForgotten{}}), "run"); err != nil {
		t.Fatal(err)
	}
	if _, ok := s.CurrentView("c"); ok || s.IsWatching("c") {
		t.Fatal("forgotten Codex remains in local state")
	}
	if _, ok := s.Cursor("c"); ok {
		t.Fatal("forgotten Codex retained replay cursor")
	}
}

func TestManualResumedWatchWithoutSnapshotCreatesHonestPartialState(t *testing.T) {
	s := NewStore()
	seq := uint64(10)
	request := &remotev1.WatchCodexRequest{CodexId: "c", AfterEventSeq: &seq, AfterHostRunId: "run"}
	response := &remotev1.WatchCodexResponse{CodexId: "c", Mode: remotev1.WatchMode_WATCH_MODE_RESUMED, HeadEventSeq: 12, ReplayFromEventSeq: 11}
	if err := s.AcceptWatch(response, request, "run"); err != nil {
		t.Fatal(err)
	}
	v, ok := s.CurrentView("c")
	if !ok || v.Codex.CodexId != "c" || v.HeadEventSeq != 10 || v.Completeness == nil || !v.Completeness.Incomplete || v.Completeness.Reason == "" {
		t.Fatalf("partial resumed state = %+v, %v", v, ok)
	}
	if err := s.Apply(event(11, &remotev1.Event_CodexUpdated{CodexUpdated: &remotev1.CodexUpdated{Codex: &remotev1.Codex{CodexId: "c", Title: "replayed"}}}), "run"); err != nil {
		t.Fatal(err)
	}
	if err := s.Apply(event(12, &remotev1.Event_WarningRaised{WarningRaised: &remotev1.WarningRaised{Warning: &remotev1.Warning{Message: "live"}}}), "run"); err != nil {
		t.Fatal(err)
	}
	v, _ = s.CurrentView("c")
	if v.HeadEventSeq != 12 || v.Codex.Title != "replayed" || !v.Completeness.Incomplete {
		t.Fatalf("replayed partial state = %+v", v)
	}
}

func TestManualResumedPartialAcceptsUnknownExistingItemChunkBaseline(t *testing.T) {
	s := NewStore()
	seq := uint64(5)
	req := &remotev1.WatchCodexRequest{CodexId: "c", AfterEventSeq: &seq, AfterHostRunId: "run"}
	resp := &remotev1.WatchCodexResponse{CodexId: "c", Mode: remotev1.WatchMode_WATCH_MODE_RESUMED, HeadEventSeq: 6, ReplayFromEventSeq: 6}
	if err := s.AcceptWatch(resp, req, "run"); err != nil {
		t.Fatal(err)
	}
	delta := &remotev1.ItemDelta{TurnId: "t", ItemId: "existing", ChunkSeq: 9, Delta: &remotev1.ItemDelta_Text{Text: "continued"}}
	if err := s.Apply(event(6, &remotev1.Event_ItemDelta{ItemDelta: delta}), "run"); err != nil {
		t.Fatalf("first partial replay delta: %v", err)
	}
	v, _ := s.CurrentView("c")
	if got := v.ActiveTurn.Items[0].GetAgentMessage().Text; got != "continued" {
		t.Fatalf("partial delta text = %q", got)
	}
}

func TestWatchResponseValidation(t *testing.T) {
	seq := uint64(5)
	paired := &remotev1.WatchCodexRequest{CodexId: "c", AfterEventSeq: &seq, AfterHostRunId: "run"}
	validView := func(head uint64) *remotev1.CurrentView {
		return &remotev1.CurrentView{Codex: &remotev1.Codex{CodexId: "c"}, HeadEventSeq: head}
	}
	tests := []struct {
		name string
		req  *remotev1.WatchCodexRequest
		resp *remotev1.WatchCodexResponse
		run  string
	}{
		{"codex mismatch", paired, &remotev1.WatchCodexResponse{CodexId: "other"}, "run"},
		{"unpaired request cursor", &remotev1.WatchCodexRequest{CodexId: "c", AfterEventSeq: &seq}, &remotev1.WatchCodexResponse{CodexId: "c"}, "run"},
		{"reset head mismatch", &remotev1.WatchCodexRequest{CodexId: "c"}, &remotev1.WatchCodexResponse{CodexId: "c", Mode: remotev1.WatchMode_WATCH_MODE_RESET, ResetReason: remotev1.WatchResetReason_WATCH_RESET_REASON_INITIAL_WATCH, HeadEventSeq: 2, ResetView: validView(1)}, "run"},
		{"reset reason absent", &remotev1.WatchCodexRequest{CodexId: "c"}, &remotev1.WatchCodexResponse{CodexId: "c", Mode: remotev1.WatchMode_WATCH_MODE_RESET, HeadEventSeq: 1, ResetView: validView(1)}, "run"},
		{"cursorless reset reason wrong", &remotev1.WatchCodexRequest{CodexId: "c"}, &remotev1.WatchCodexResponse{CodexId: "c", Mode: remotev1.WatchMode_WATCH_MODE_RESET, ResetReason: remotev1.WatchResetReason_WATCH_RESET_REASON_CURSOR_UNAVAILABLE, HeadEventSeq: 1, ResetView: validView(1)}, "run"},
		{"cross-run reset reason wrong", paired, &remotev1.WatchCodexResponse{CodexId: "c", Mode: remotev1.WatchMode_WATCH_MODE_RESET, ResetReason: remotev1.WatchResetReason_WATCH_RESET_REASON_CURSOR_UNAVAILABLE, HeadEventSeq: 1, ResetView: validView(1)}, "new-run"},
		{"same-run restarted reason", paired, &remotev1.WatchCodexResponse{CodexId: "c", Mode: remotev1.WatchMode_WATCH_MODE_RESET, ResetReason: remotev1.WatchResetReason_WATCH_RESET_REASON_HOST_RESTARTED, HeadEventSeq: 1, ResetView: validView(1)}, "run"},
		{"resumed cursor absent", &remotev1.WatchCodexRequest{CodexId: "c"}, &remotev1.WatchCodexResponse{CodexId: "c", Mode: remotev1.WatchMode_WATCH_MODE_RESUMED}, "run"},
		{"resumed foreign run", paired, &remotev1.WatchCodexResponse{CodexId: "c", Mode: remotev1.WatchMode_WATCH_MODE_RESUMED, HeadEventSeq: 5, ReplayFromEventSeq: 6}, "new-run"},
		{"resumed head behind", paired, &remotev1.WatchCodexResponse{CodexId: "c", Mode: remotev1.WatchMode_WATCH_MODE_RESUMED, HeadEventSeq: 4, ReplayFromEventSeq: 6}, "run"},
		{"resumed replay wrong", paired, &remotev1.WatchCodexResponse{CodexId: "c", Mode: remotev1.WatchMode_WATCH_MODE_RESUMED, HeadEventSeq: 6, ReplayFromEventSeq: 5}, "run"},
		{"resumed reset data", paired, &remotev1.WatchCodexResponse{CodexId: "c", Mode: remotev1.WatchMode_WATCH_MODE_RESUMED, HeadEventSeq: 6, ReplayFromEventSeq: 6, ResetView: validView(6)}, "run"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if err := NewStore().AcceptWatch(test.resp, test.req, test.run); !errors.Is(err, ErrInvalidEvent) {
				t.Fatalf("validation error = %v", err)
			}
		})
	}
}

func TestReducerAllEightEventVariants(t *testing.T) {
	s := resetStore(t, 0)
	events := []*remotev1.Event{
		event(1, &remotev1.Event_CodexUpdated{CodexUpdated: &remotev1.CodexUpdated{Codex: &remotev1.Codex{CodexId: "c", Title: "demo", Status: remotev1.CodexStatus_CODEX_STATUS_IDLE}}}),
		event(2, &remotev1.Event_TurnUpdated{TurnUpdated: &remotev1.TurnUpdated{TurnId: "t", Status: remotev1.TurnStatus_TURN_STATUS_RUNNING, StartedAtUnixMs: 20}}),
		event(3, &remotev1.Event_ItemStarted{ItemStarted: &remotev1.ItemStarted{Item: agentItem("i", "t", "a")}}),
		event(4, &remotev1.Event_ItemDelta{ItemDelta: &remotev1.ItemDelta{TurnId: "t", ItemId: "i", ChunkSeq: 1, Delta: &remotev1.ItemDelta_Text{Text: "b"}}}),
		event(5, &remotev1.Event_ItemUpdated{ItemUpdated: &remotev1.ItemUpdated{Item: agentItem("i", "t", "abc")}}),
		event(6, &remotev1.Event_ItemCompleted{ItemCompleted: &remotev1.ItemCompleted{Item: &remotev1.Item{ItemId: "cmd", TurnId: "t", Status: remotev1.ItemStatus_ITEM_STATUS_COMPLETED, Content: &remotev1.Item_Command{Command: &remotev1.CommandItem{Argv: []string{"true"}, HasExitCode: true}}}}}),
		event(7, &remotev1.Event_PendingRequestUpdated{PendingRequestUpdated: &remotev1.PendingRequestUpdated{Request: &remotev1.PendingRequest{Request: &remotev1.PendingRequest_UserInput{UserInput: &remotev1.UserInputRequestState{UserInputRequestId: "u", TurnId: "t", Questions: []*remotev1.UserInputQuestion{{QuestionId: "q", Prompt: "choose", Options: []*remotev1.UserInputOption{{OptionId: "o", Label: "One"}}}}}}}}}),
		{CodexId: "c", EventSeq: 8, OccurredAtUnixMs: 80, Completeness: &remotev1.Completeness{Incomplete: true, Reason: "bounded"}, Event: &remotev1.Event_WarningRaised{WarningRaised: &remotev1.WarningRaised{Warning: &remotev1.Warning{Message: "watch out"}}}},
	}
	events[3].Completeness = &remotev1.Completeness{Truncated: true, OriginalSizeBytes: 20, Reason: "delta bounded"}
	for _, e := range events {
		if err := s.Apply(e, "run"); err != nil {
			t.Fatalf("apply seq %d: %v", e.EventSeq, err)
		}
	}
	v, ok := s.CurrentView("c")
	if !ok || v.HeadEventSeq != 8 || v.Codex.Title != "demo" || v.Codex.Status != remotev1.CodexStatus_CODEX_STATUS_WAITING_FOR_USER_INPUT {
		t.Fatalf("view identity/status = %+v", v)
	}
	if v.ActiveTurn == nil || v.ActiveTurn.TurnId != "t" || len(v.ActiveTurn.Items) != 2 || v.ActiveTurn.Items[0].GetAgentMessage().Text != "abc" {
		t.Fatalf("turn/items = %+v", v.ActiveTurn)
	}
	if v.ActiveTurn.Completeness == nil || !v.ActiveTurn.Completeness.Truncated {
		t.Fatalf("delta completeness not propagated to turn: %+v", v.ActiveTurn.Completeness)
	}
	if len(v.PendingRequests) != 1 || len(v.PendingRequests[0].GetUserInput().Questions) != 1 {
		t.Fatalf("pending detail lost: %+v", v.PendingRequests)
	}
	if len(v.Codex.Warnings) != 1 || v.Completeness == nil || !v.Completeness.Incomplete {
		t.Fatalf("warning/completeness missing: %+v", v)
	}
	// Snapshots are isolated.
	v.PendingRequests[0].GetUserInput().Questions[0].Prompt = "bad"
	again, _ := s.CurrentView("c")
	if again.PendingRequests[0].GetUserInput().Questions[0].Prompt != "choose" {
		t.Fatal("CurrentView returned mutable internal state")
	}
}

func TestPendingResolutionAndTerminalTurn(t *testing.T) {
	s := resetStore(t, 0)
	apply := func(e *remotev1.Event) {
		t.Helper()
		if err := s.Apply(e, "run"); err != nil {
			t.Fatal(err)
		}
	}
	apply(event(1, &remotev1.Event_TurnUpdated{TurnUpdated: &remotev1.TurnUpdated{TurnId: "t", Status: remotev1.TurnStatus_TURN_STATUS_RUNNING}}))
	apply(event(2, &remotev1.Event_PendingRequestUpdated{PendingRequestUpdated: &remotev1.PendingRequestUpdated{Request: &remotev1.PendingRequest{Request: &remotev1.PendingRequest_Approval{Approval: &remotev1.Approval{ApprovalId: "a", Status: remotev1.ApprovalStatus_APPROVAL_STATUS_PENDING}}}}}))
	apply(event(3, &remotev1.Event_PendingRequestUpdated{PendingRequestUpdated: &remotev1.PendingRequestUpdated{Request: &remotev1.PendingRequest{Request: &remotev1.PendingRequest_Approval{Approval: &remotev1.Approval{ApprovalId: "a", Status: remotev1.ApprovalStatus_APPROVAL_STATUS_ALLOWED, ResolvedDecision: remotev1.ApprovalDecision_APPROVAL_DECISION_ALLOW}}}}}))
	v, _ := s.CurrentView("c")
	if len(v.PendingRequests) != 0 || v.Codex.Status != remotev1.CodexStatus_CODEX_STATUS_RUNNING {
		t.Fatalf("resolved approval view = %+v", v)
	}
	apply(event(4, &remotev1.Event_TurnUpdated{TurnUpdated: &remotev1.TurnUpdated{TurnId: "t", Status: remotev1.TurnStatus_TURN_STATUS_FAILED, Failure: &remotev1.Error{Message: "boom"}}}))
	v, _ = s.CurrentView("c")
	if v.ActiveTurn != nil || v.Codex.Status != remotev1.CodexStatus_CODEX_STATUS_ERROR || v.Codex.ActiveTurnId != "" {
		t.Fatalf("terminal turn view = %+v", v)
	}
}

func TestPendingStatusRecomputedFromAllRemainingRequests(t *testing.T) {
	approval := func(status remotev1.ApprovalStatus) *remotev1.PendingRequest {
		return &remotev1.PendingRequest{Request: &remotev1.PendingRequest_Approval{Approval: &remotev1.Approval{ApprovalId: "a", Status: status}}}
	}
	userInput := func(resolved bool) *remotev1.PendingRequest {
		return &remotev1.PendingRequest{Request: &remotev1.PendingRequest_UserInput{UserInput: &remotev1.UserInputRequestState{UserInputRequestId: "u", Resolved: resolved}}}
	}
	tests := []struct {
		name       string
		first      *remotev1.PendingRequest
		second     *remotev1.PendingRequest
		resolved   *remotev1.PendingRequest
		wantStatus remotev1.CodexStatus
	}{
		{"resolve approval leaves user input", approval(remotev1.ApprovalStatus_APPROVAL_STATUS_PENDING), userInput(false), approval(remotev1.ApprovalStatus_APPROVAL_STATUS_ALLOWED), remotev1.CodexStatus_CODEX_STATUS_WAITING_FOR_USER_INPUT},
		{"resolve user input leaves approval", userInput(false), approval(remotev1.ApprovalStatus_APPROVAL_STATUS_PENDING), userInput(true), remotev1.CodexStatus_CODEX_STATUS_WAITING_FOR_APPROVAL},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			s := resetStore(t, 0)
			apply := func(seq uint64, pending *remotev1.PendingRequest) {
				t.Helper()
				if err := s.Apply(event(seq, &remotev1.Event_PendingRequestUpdated{PendingRequestUpdated: &remotev1.PendingRequestUpdated{Request: pending}}), "run"); err != nil {
					t.Fatal(err)
				}
			}
			apply(1, test.first)
			apply(2, test.second)
			v, _ := s.CurrentView("c")
			if v.Codex.Status != remotev1.CodexStatus_CODEX_STATUS_WAITING_FOR_APPROVAL {
				t.Fatalf("approval priority status = %s", v.Codex.Status)
			}
			apply(3, test.resolved)
			v, _ = s.CurrentView("c")
			if len(v.PendingRequests) != 1 || v.Codex.Status != test.wantStatus {
				t.Fatalf("remaining pending/status = %+v / %s", v.PendingRequests, v.Codex.Status)
			}
		})
	}
}

func TestEventAndChunkGapDetection(t *testing.T) {
	newItem := resetStore(t, 0)
	if err := newItem.Apply(event(1, &remotev1.Event_ItemDelta{ItemDelta: &remotev1.ItemDelta{TurnId: "t", ItemId: "new", ChunkSeq: 2, Delta: &remotev1.ItemDelta_Text{Text: "bad"}}}), "run"); !errors.Is(err, ErrChunkGap) {
		t.Fatalf("new item initial chunk error = %v", err)
	}

	s := NewStore()
	reset := &remotev1.CurrentView{Codex: &remotev1.Codex{CodexId: "c"}, ActiveTurn: &remotev1.TurnSnapshot{TurnId: "t", Items: []*remotev1.Item{agentItem("i", "t", "")}}}
	reset.HeadEventSeq = 10
	if err := s.AcceptWatch(&remotev1.WatchCodexResponse{CodexId: "c", Mode: remotev1.WatchMode_WATCH_MODE_RESET, HeadEventSeq: 10, ResetView: reset, ResetReason: remotev1.WatchResetReason_WATCH_RESET_REASON_INITIAL_WATCH}, &remotev1.WatchCodexRequest{CodexId: "c"}, "run"); err != nil {
		t.Fatal(err)
	}
	first := event(11, &remotev1.Event_ItemDelta{ItemDelta: &remotev1.ItemDelta{TurnId: "t", ItemId: "i", ChunkSeq: 9, Delta: &remotev1.ItemDelta_Text{Text: "a"}}})
	if err := s.Apply(first, "run"); err != nil {
		t.Fatal(err)
	}
	if err := s.Apply(event(13, &remotev1.Event_ItemDelta{ItemDelta: &remotev1.ItemDelta{TurnId: "t", ItemId: "i", ChunkSeq: 10, Delta: &remotev1.ItemDelta_Text{Text: "b"}}}), "run"); !errors.Is(err, ErrEventGap) {
		t.Fatalf("event gap error = %v", err)
	}
	if err := s.Apply(event(12, &remotev1.Event_ItemDelta{ItemDelta: &remotev1.ItemDelta{TurnId: "t", ItemId: "i", ChunkSeq: 11, Delta: &remotev1.ItemDelta_Text{Text: "b"}}}), "run"); !errors.Is(err, ErrChunkGap) {
		t.Fatalf("chunk gap error = %v", err)
	}
	if err := s.Apply(event(12, &remotev1.Event_ItemDelta{ItemDelta: &remotev1.ItemDelta{TurnId: "t", ItemId: "i", ChunkSeq: 10, Delta: &remotev1.ItemDelta_Text{Text: "b"}}}), "run"); err != nil {
		t.Fatal(err)
	}
	// Duplicate event delivery is harmless and does not append twice.
	if err := s.Apply(event(12, &remotev1.Event_ItemDelta{ItemDelta: &remotev1.ItemDelta{TurnId: "t", ItemId: "i", ChunkSeq: 10, Delta: &remotev1.ItemDelta_Text{Text: "b"}}}), "run"); err != nil {
		t.Fatal(err)
	}
	v, _ := s.CurrentView("c")
	if got := v.ActiveTurn.Items[0].GetAgentMessage().Text; got != "ab" {
		t.Fatalf("delta text = %q", got)
	}
}

func TestStoreConcurrentSnapshotsAndEvents(t *testing.T) {
	s := resetStore(t, 0)
	const n = 200
	var readers sync.WaitGroup
	for i := 0; i < 8; i++ {
		readers.Add(1)
		go func() {
			defer readers.Done()
			for j := 0; j < n; j++ {
				_, _ = s.CurrentView("c")
				_, _ = s.Cursor("c")
			}
		}()
	}
	for i := 1; i <= n; i++ {
		if err := s.Apply(event(uint64(i), &remotev1.Event_CodexUpdated{CodexUpdated: &remotev1.CodexUpdated{Codex: &remotev1.Codex{CodexId: "c", Title: fmt.Sprint(i)}}}), "run"); err != nil {
			t.Fatal(err)
		}
	}
	readers.Wait()
	v, _ := s.CurrentView("c")
	if v.HeadEventSeq != n || v.Codex.Title != fmt.Sprint(n) {
		t.Fatalf("final view = %+v", v)
	}
}

func resetStore(t *testing.T, head uint64) *Store {
	t.Helper()
	s := NewStore()
	view := &remotev1.CurrentView{Codex: &remotev1.Codex{CodexId: "c", Status: remotev1.CodexStatus_CODEX_STATUS_IDLE}, HeadEventSeq: head}
	if err := s.AcceptWatch(&remotev1.WatchCodexResponse{CodexId: "c", Mode: remotev1.WatchMode_WATCH_MODE_RESET, HeadEventSeq: head, ResetView: view, ResetReason: remotev1.WatchResetReason_WATCH_RESET_REASON_INITIAL_WATCH}, &remotev1.WatchCodexRequest{CodexId: "c"}, "run"); err != nil {
		t.Fatal(err)
	}
	return s
}

func event(seq uint64, body any) *remotev1.Event {
	e := &remotev1.Event{CodexId: "c", EventSeq: seq, OccurredAtUnixMs: int64(seq * 10)}
	switch body := body.(type) {
	case *remotev1.Event_CodexUpdated:
		e.Event = body
	case *remotev1.Event_CodexForgotten:
		e.Event = body
	case *remotev1.Event_TurnUpdated:
		e.Event = body
	case *remotev1.Event_ItemStarted:
		e.Event = body
	case *remotev1.Event_ItemDelta:
		e.Event = body
	case *remotev1.Event_ItemUpdated:
		e.Event = body
	case *remotev1.Event_ItemCompleted:
		e.Event = body
	case *remotev1.Event_PendingRequestUpdated:
		e.Event = body
	case *remotev1.Event_WarningRaised:
		e.Event = body
	default:
		panic(fmt.Sprintf("unsupported event body %T", body))
	}
	return e
}

func agentItem(id, turn, text string) *remotev1.Item {
	return &remotev1.Item{ItemId: id, TurnId: turn, Status: remotev1.ItemStatus_ITEM_STATUS_RUNNING, Content: &remotev1.Item_AgentMessage{AgentMessage: &remotev1.AgentMessageItem{Text: text}}}
}
