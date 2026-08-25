// Package state maintains the client-side projection of watched Codex state.
package state

import (
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"

	remotev1 "github.com/FireflyTang/codex-remote-protocol/gen/go/codex/remote/v1"
	"google.golang.org/protobuf/proto"
)

var (
	ErrInvalidEvent = errors.New("invalid event")
	ErrEventGap     = errors.New("event sequence gap")
	ErrChunkGap     = errors.New("item delta chunk sequence gap")
)

// Cursor is a paired replay cursor. EventSeq must never be sent without the
// HostRunID that assigned it.
type Cursor struct {
	EventSeq  uint64
	HostRunID string
}

type entry struct {
	view    *remotev1.CurrentView
	cursor  Cursor
	watched bool
	chunks  map[string]chunkCursor
	// cursorOnly means the watch resumed without a RESET snapshot. An item's
	// first replayed delta may therefore continue a pre-cursor chunk sequence.
	cursorOnly bool
}

type chunkCursor struct {
	last    uint64
	unknown bool
}

// Store is safe for concurrent RPC, event reader, and UI goroutines.
type Store struct {
	mu      sync.RWMutex
	entries map[string]*entry
}

func NewStore() *Store { return &Store{entries: make(map[string]*entry)} }

// CurrentView returns an isolated snapshot; callers cannot mutate the reducer.
func (s *Store) CurrentView(codexID string) (*remotev1.CurrentView, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	e := s.entries[codexID]
	if e == nil || e.view == nil {
		return nil, false
	}
	return proto.Clone(e.view).(*remotev1.CurrentView), true
}

func (s *Store) Cursor(codexID string) (Cursor, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	e := s.entries[codexID]
	if e == nil || e.cursor.HostRunID == "" {
		return Cursor{}, false
	}
	return e.cursor, true
}

// WatchRequest creates either an initial watch or a correctly paired replay
// request. An event sequence is never emitted on its own.
func (s *Store) WatchRequest(codexID string) *remotev1.WatchCodexRequest {
	req := &remotev1.WatchCodexRequest{CodexId: codexID}
	if cursor, ok := s.Cursor(codexID); ok {
		seq := cursor.EventSeq
		req.AfterEventSeq = &seq
		req.AfterHostRunId = cursor.HostRunID
	}
	return req
}

func (s *Store) WatchedCodexes() []string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	ids := make([]string, 0, len(s.entries))
	for id, e := range s.entries {
		if e.watched {
			ids = append(ids, id)
		}
	}
	sort.Strings(ids)
	return ids
}

func (s *Store) IsWatching(codexID string) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	e := s.entries[codexID]
	return e != nil && e.watched
}

func (s *Store) Unwatch(codexID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if e := s.entries[codexID]; e != nil {
		e.watched = false
	}
}

// AcceptWatch applies the response before replay events can be read. RESET
// replaces local state. RESUMED is anchored to the cursor in the request: when
// a manual caller supplies a valid cursor without a local snapshot, the Store
// creates an explicitly incomplete projection and applies replay from there.
func (s *Store) AcceptWatch(resp *remotev1.WatchCodexResponse, request *remotev1.WatchCodexRequest, hostRunID string) error {
	if resp == nil || request == nil || resp.CodexId == "" || request.CodexId == "" || resp.CodexId != request.CodexId || hostRunID == "" {
		return fmt.Errorf("%w: incomplete watch response", ErrInvalidEvent)
	}
	if (request.AfterEventSeq == nil) != (request.AfterHostRunId == "") {
		return fmt.Errorf("%w: watch request cursor is not paired", ErrInvalidEvent)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	e := s.ensureLocked(resp.CodexId)
	switch resp.Mode {
	case remotev1.WatchMode_WATCH_MODE_RESET:
		view := resp.ResetView
		if view == nil || view.Codex == nil || view.Codex.CodexId != resp.CodexId {
			return fmt.Errorf("%w: RESET has no matching CurrentView", ErrInvalidEvent)
		}
		if view.HeadEventSeq != resp.HeadEventSeq {
			return fmt.Errorf("%w: RESET head_event_seq %d does not match CurrentView %d", ErrInvalidEvent, resp.HeadEventSeq, view.HeadEventSeq)
		}
		if resp.ResetReason == remotev1.WatchResetReason_WATCH_RESET_REASON_UNSPECIFIED {
			return fmt.Errorf("%w: RESET has no reset_reason", ErrInvalidEvent)
		}
		if request.AfterEventSeq == nil && resp.ResetReason != remotev1.WatchResetReason_WATCH_RESET_REASON_INITIAL_WATCH {
			return fmt.Errorf("%w: cursorless watch RESET must be INITIAL_WATCH", ErrInvalidEvent)
		}
		if request.AfterEventSeq != nil && request.AfterHostRunId != hostRunID && resp.ResetReason != remotev1.WatchResetReason_WATCH_RESET_REASON_HOST_RESTARTED {
			return fmt.Errorf("%w: cross-run watch RESET must be HOST_RESTARTED", ErrInvalidEvent)
		}
		if request.AfterEventSeq != nil && request.AfterHostRunId == hostRunID && (resp.ResetReason == remotev1.WatchResetReason_WATCH_RESET_REASON_INITIAL_WATCH || resp.ResetReason == remotev1.WatchResetReason_WATCH_RESET_REASON_HOST_RESTARTED) {
			return fmt.Errorf("%w: same-run cursor RESET has inconsistent reset_reason", ErrInvalidEvent)
		}
		e.view = proto.Clone(view).(*remotev1.CurrentView)
		e.cursor = Cursor{EventSeq: resp.HeadEventSeq, HostRunID: hostRunID}
		e.chunks = inferChunks(e.view)
		e.cursorOnly = false
	case remotev1.WatchMode_WATCH_MODE_RESUMED:
		if request.AfterEventSeq == nil || request.AfterHostRunId == "" {
			return fmt.Errorf("%w: RESUMED has no paired request cursor", ErrInvalidEvent)
		}
		if request.AfterHostRunId != hostRunID {
			return fmt.Errorf("%w: RESUMED request cursor belongs to another host run", ErrInvalidEvent)
		}
		if resp.HeadEventSeq < *request.AfterEventSeq {
			return fmt.Errorf("%w: RESUMED head %d precedes cursor %d", ErrInvalidEvent, resp.HeadEventSeq, *request.AfterEventSeq)
		}
		if *request.AfterEventSeq == ^uint64(0) || resp.ReplayFromEventSeq != *request.AfterEventSeq+1 {
			return fmt.Errorf("%w: RESUMED replay_from_event_seq does not follow cursor", ErrInvalidEvent)
		}
		if resp.ResetView != nil || resp.ResetReason != remotev1.WatchResetReason_WATCH_RESET_REASON_UNSPECIFIED {
			return fmt.Errorf("%w: RESUMED unexpectedly contains RESET data", ErrInvalidEvent)
		}
		cursorMatches := e.cursor.EventSeq == *request.AfterEventSeq && e.cursor.HostRunID == request.AfterHostRunId && e.view != nil
		if !cursorMatches {
			e.view = &remotev1.CurrentView{
				Codex:        &remotev1.Codex{CodexId: resp.CodexId},
				HeadEventSeq: *request.AfterEventSeq,
				Completeness: &remotev1.Completeness{Incomplete: true, Reason: "watch resumed without RESET baseline; state contains only replayed activity"},
			}
			e.cursor = Cursor{EventSeq: *request.AfterEventSeq, HostRunID: request.AfterHostRunId}
			e.chunks = make(map[string]chunkCursor)
			e.cursorOnly = true
		}
	default:
		return fmt.Errorf("%w: unsupported watch mode %s", ErrInvalidEvent, resp.Mode)
	}
	e.watched = true
	return nil
}

// Apply applies one canonical event exactly once. A gap is an explicit error;
// silently rendering a partial state would make restart/replay bugs invisible.
func (s *Store) Apply(event *remotev1.Event, hostRunID string) error {
	if event == nil || event.CodexId == "" || event.Event == nil || event.EventSeq == 0 || hostRunID == "" {
		return fmt.Errorf("%w: missing event identity or payload", ErrInvalidEvent)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	e := s.entries[event.CodexId]
	if e == nil || !e.watched || e.cursor.HostRunID == "" {
		return fmt.Errorf("%w: event for unwatched codex %q", ErrInvalidEvent, event.CodexId)
	}
	if e.cursor.HostRunID != hostRunID {
		return fmt.Errorf("%w: event belongs to unexpected host run", ErrInvalidEvent)
	}
	if event.EventSeq <= e.cursor.EventSeq {
		return nil // duplicate replay delivery
	}
	if event.EventSeq != e.cursor.EventSeq+1 {
		return fmt.Errorf("%w: got %d after %d", ErrEventGap, event.EventSeq, e.cursor.EventSeq)
	}
	if event.GetCodexForgotten() != nil {
		delete(s.entries, event.CodexId)
		return nil
	}
	if e.view == nil {
		e.view = &remotev1.CurrentView{}
	}
	if err := applyLocked(e, event); err != nil {
		return err
	}
	if delta := event.GetItemDelta(); delta != nil && event.Completeness != nil && e.view.ActiveTurn != nil {
		if item := findItem(e.view.ActiveTurn, delta.ItemId); item != nil {
			item.Completeness = mergeCompleteness(item.Completeness, event.Completeness)
			e.view.ActiveTurn.Completeness = mergeCompleteness(e.view.ActiveTurn.Completeness, event.Completeness)
		}
	}
	e.cursor.EventSeq = event.EventSeq
	e.view.HeadEventSeq = event.EventSeq
	e.view.GeneratedAtUnixMs = event.OccurredAtUnixMs
	e.view.Completeness = mergeCompleteness(e.view.Completeness, event.Completeness)
	return nil
}

func (s *Store) ensureLocked(id string) *entry {
	e := s.entries[id]
	if e == nil {
		e = &entry{chunks: make(map[string]chunkCursor)}
		s.entries[id] = e
	}
	return e
}

func applyLocked(e *entry, event *remotev1.Event) error {
	v := e.view
	switch body := event.Event.(type) {
	case *remotev1.Event_CodexUpdated:
		if body.CodexUpdated == nil || body.CodexUpdated.Codex == nil {
			return fmt.Errorf("%w: empty codex update", ErrInvalidEvent)
		}
		v.Codex = proto.Clone(body.CodexUpdated.Codex).(*remotev1.Codex)
	case *remotev1.Event_TurnUpdated:
		u := body.TurnUpdated
		if u == nil || u.TurnId == "" {
			return fmt.Errorf("%w: empty turn update", ErrInvalidEvent)
		}
		if u.Status == remotev1.TurnStatus_TURN_STATUS_RUNNING {
			turn := ensureTurn(v, u.TurnId)
			turn.Status, turn.StartedAtUnixMs, turn.CompletedAtUnixMs = u.Status, u.StartedAtUnixMs, u.CompletedAtUnixMs
			turn.Failure = cloneError(u.Failure)
			if v.Codex != nil {
				v.Codex.Status = remotev1.CodexStatus_CODEX_STATUS_RUNNING
				v.Codex.ActiveTurnId = u.TurnId
			}
		} else {
			v.ActiveTurn = nil
			if v.Codex != nil {
				v.Codex.Status = remotev1.CodexStatus_CODEX_STATUS_IDLE
				if u.Status == remotev1.TurnStatus_TURN_STATUS_FAILED {
					v.Codex.Status = remotev1.CodexStatus_CODEX_STATUS_ERROR
				}
				v.Codex.ActiveTurnId = ""
			}
		}
	case *remotev1.Event_ItemStarted:
		if body.ItemStarted == nil {
			return fmt.Errorf("%w: empty item start", ErrInvalidEvent)
		}
		return applyItem(e, body.ItemStarted.GetItem(), true)
	case *remotev1.Event_ItemUpdated:
		if body.ItemUpdated == nil {
			return fmt.Errorf("%w: empty item update", ErrInvalidEvent)
		}
		return applyItem(e, body.ItemUpdated.GetItem(), false)
	case *remotev1.Event_ItemCompleted:
		if body.ItemCompleted == nil {
			return fmt.Errorf("%w: empty item completion", ErrInvalidEvent)
		}
		return applyItem(e, body.ItemCompleted.GetItem(), false)
	case *remotev1.Event_ItemDelta:
		return applyDelta(e, body.ItemDelta)
	case *remotev1.Event_PendingRequestUpdated:
		if body.PendingRequestUpdated == nil {
			return fmt.Errorf("%w: empty pending request update", ErrInvalidEvent)
		}
		return applyPending(v, body.PendingRequestUpdated.GetRequest())
	case *remotev1.Event_WarningRaised:
		if body.WarningRaised == nil || body.WarningRaised.Warning == nil {
			return fmt.Errorf("%w: empty warning", ErrInvalidEvent)
		}
		if v.Codex == nil {
			v.Codex = &remotev1.Codex{}
		}
		v.Codex.Warnings = append(v.Codex.Warnings, proto.Clone(body.WarningRaised.Warning).(*remotev1.Warning))
	case *remotev1.Event_WorkspaceAccessStateUpdated:
		if body.WorkspaceAccessStateUpdated == nil || body.WorkspaceAccessStateUpdated.AccessState == nil {
			return fmt.Errorf("%w: empty workspace access state update", ErrInvalidEvent)
		}
		candidate := body.WorkspaceAccessStateUpdated.AccessState
		if v.WorkspaceAccessState == nil || candidate.Generation >= v.WorkspaceAccessState.Generation {
			v.WorkspaceAccessState = proto.Clone(candidate).(*remotev1.WorkspaceAccessState)
		}
	default:
		return fmt.Errorf("%w: unsupported event payload", ErrInvalidEvent)
	}
	return nil
}

func applyItem(e *entry, item *remotev1.Item, started bool) error {
	if item == nil || item.ItemId == "" || item.TurnId == "" {
		return fmt.Errorf("%w: incomplete item", ErrInvalidEvent)
	}
	v := e.view
	turn := ensureTurn(v, item.TurnId)
	upsertItem(turn, proto.Clone(item).(*remotev1.Item))
	if started {
		e.chunks[item.TurnId+"\x00"+item.ItemId] = chunkCursor{}
	}
	turn.Completeness = mergeCompleteness(turn.Completeness, item.Completeness)
	v.Completeness = mergeCompleteness(v.Completeness, item.Completeness)
	return nil
}

func applyDelta(e *entry, delta *remotev1.ItemDelta) error {
	if delta == nil || delta.ItemId == "" || delta.TurnId == "" || delta.ChunkSeq == 0 || delta.Delta == nil {
		return fmt.Errorf("%w: incomplete item delta", ErrInvalidEvent)
	}
	key := delta.TurnId + "\x00" + delta.ItemId
	cursor, observed := e.chunks[key]
	if observed && !cursor.unknown && delta.ChunkSeq <= cursor.last {
		return nil
	}
	// A RESET snapshot cannot encode the server's per-item chunk counter, so
	// the first post-RESET chunk establishes the local baseline. Thereafter the
	// sequence is strict, including across same-run reconnect/replay.
	if !observed && !e.cursorOnly && delta.ChunkSeq != 1 {
		return fmt.Errorf("%w: new item %q starts at %d", ErrChunkGap, delta.ItemId, delta.ChunkSeq)
	}
	if observed && !cursor.unknown && delta.ChunkSeq != cursor.last+1 {
		return fmt.Errorf("%w: item %q got %d after %d", ErrChunkGap, delta.ItemId, delta.ChunkSeq, cursor.last)
	}
	turn := ensureTurn(e.view, delta.TurnId)
	item := findItem(turn, delta.ItemId)
	if item == nil {
		item = &remotev1.Item{ItemId: delta.ItemId, TurnId: delta.TurnId, Status: remotev1.ItemStatus_ITEM_STATUS_RUNNING}
		switch delta.Delta.(type) {
		case *remotev1.ItemDelta_CommandOutput:
			item.Content = &remotev1.Item_Command{Command: &remotev1.CommandItem{}}
		default:
			item.Content = &remotev1.Item_AgentMessage{AgentMessage: &remotev1.AgentMessageItem{}}
		}
		turn.Items = append(turn.Items, item)
	}
	switch body := delta.Delta.(type) {
	case *remotev1.ItemDelta_Text:
		if !appendText(item, body.Text) {
			return fmt.Errorf("%w: text delta does not match item %q", ErrInvalidEvent, item.ItemId)
		}
	case *remotev1.ItemDelta_CommandOutput:
		if body.CommandOutput == nil {
			return fmt.Errorf("%w: empty command output", ErrInvalidEvent)
		}
		if item.GetCommand() == nil {
			return fmt.Errorf("%w: command delta does not match item %q", ErrInvalidEvent, item.ItemId)
		}
		item.GetCommand().Output += body.CommandOutput.Text
	default:
		return fmt.Errorf("%w: unsupported delta", ErrInvalidEvent)
	}
	e.chunks[key] = chunkCursor{last: delta.ChunkSeq}
	return nil
}

func appendText(item *remotev1.Item, text string) bool {
	switch {
	case item.GetAgentMessage() != nil:
		item.GetAgentMessage().Text += text
	case item.GetReasoningSummary() != nil:
		item.GetReasoningSummary().Text += text
	case item.GetCommand() != nil:
		item.GetCommand().Output += text
	case item.GetFileChange() != nil:
		item.GetFileChange().UnifiedDiff += text
	default:
		return false
	}
	return true
}

func applyPending(v *remotev1.CurrentView, pending *remotev1.PendingRequest) error {
	id, resolved := pendingIdentity(pending)
	if id == "" {
		return fmt.Errorf("%w: empty pending request", ErrInvalidEvent)
	}
	for i, old := range v.PendingRequests {
		oldID, _ := pendingIdentity(old)
		if oldID != id {
			continue
		}
		if resolved {
			v.PendingRequests = append(v.PendingRequests[:i], v.PendingRequests[i+1:]...)
		} else {
			v.PendingRequests[i] = proto.Clone(pending).(*remotev1.PendingRequest)
		}
		recalculatePendingStatus(v)
		return nil
	}
	if !resolved {
		v.PendingRequests = append(v.PendingRequests, proto.Clone(pending).(*remotev1.PendingRequest))
	}
	recalculatePendingStatus(v)
	return nil
}

// recalculatePendingStatus derives status from the complete remaining set.
// Approval wins when both kinds are pending because it gates execution; user
// input is next, followed by active-turn and idle fallbacks.
func recalculatePendingStatus(v *remotev1.CurrentView) {
	if v.Codex == nil {
		return
	}
	for _, pending := range v.PendingRequests {
		if pending.GetApproval() != nil {
			v.Codex.Status = remotev1.CodexStatus_CODEX_STATUS_WAITING_FOR_APPROVAL
			return
		}
	}
	for _, pending := range v.PendingRequests {
		if pending.GetUserInput() != nil {
			v.Codex.Status = remotev1.CodexStatus_CODEX_STATUS_WAITING_FOR_USER_INPUT
			return
		}
	}
	v.Codex.Status = remotev1.CodexStatus_CODEX_STATUS_IDLE
	if v.ActiveTurn != nil {
		v.Codex.Status = remotev1.CodexStatus_CODEX_STATUS_RUNNING
	}
}

func pendingIdentity(p *remotev1.PendingRequest) (string, bool) {
	if p == nil {
		return "", false
	}
	if a := p.GetApproval(); a != nil {
		return a.ApprovalId, a.Status != remotev1.ApprovalStatus_APPROVAL_STATUS_PENDING
	}
	if u := p.GetUserInput(); u != nil {
		return u.UserInputRequestId, u.Resolved
	}
	return "", false
}

func ensureTurn(v *remotev1.CurrentView, id string) *remotev1.TurnSnapshot {
	if v.ActiveTurn == nil || v.ActiveTurn.TurnId != id {
		v.ActiveTurn = &remotev1.TurnSnapshot{TurnId: id, Status: remotev1.TurnStatus_TURN_STATUS_RUNNING}
	}
	return v.ActiveTurn
}

func upsertItem(turn *remotev1.TurnSnapshot, item *remotev1.Item) {
	for i, old := range turn.Items {
		if old.ItemId == item.ItemId {
			turn.Items[i] = item
			return
		}
	}
	turn.Items = append(turn.Items, item)
}

func findItem(turn *remotev1.TurnSnapshot, id string) *remotev1.Item {
	for _, item := range turn.Items {
		if item.ItemId == id {
			return item
		}
	}
	return nil
}

func inferChunks(view *remotev1.CurrentView) map[string]chunkCursor {
	// CurrentView deliberately contains no chunk counters. After RESET the next
	// chunk for an item already present establishes a baseline; a brand-new item
	// still must start at one. A resumed watch retains observed counters.
	out := make(map[string]chunkCursor)
	if view != nil && view.ActiveTurn != nil {
		for _, item := range view.ActiveTurn.Items {
			if item != nil && item.ItemId != "" {
				out[view.ActiveTurn.TurnId+"\x00"+item.ItemId] = chunkCursor{unknown: true}
			}
		}
	}
	return out
}

func cloneError(in *remotev1.Error) *remotev1.Error {
	if in == nil {
		return nil
	}
	return proto.Clone(in).(*remotev1.Error)
}

func mergeCompleteness(a, b *remotev1.Completeness) *remotev1.Completeness {
	if a == nil && b == nil {
		return nil
	}
	if a == nil {
		return proto.Clone(b).(*remotev1.Completeness)
	}
	out := proto.Clone(a).(*remotev1.Completeness)
	if b == nil {
		return out
	}
	out.Truncated = out.Truncated || b.Truncated
	out.Incomplete = out.Incomplete || b.Incomplete
	if b.OriginalSizeBytes > out.OriginalSizeBytes {
		out.OriginalSizeBytes = b.OriginalSizeBytes
	}
	if b.Reason != "" && !strings.Contains(out.Reason, b.Reason) {
		if out.Reason != "" {
			out.Reason += "; "
		}
		out.Reason += b.Reason
	}
	return out
}
