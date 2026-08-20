package cli

import (
	"bytes"
	"strings"
	"testing"

	remotev1 "github.com/FireflyTang/codex-remote-client/protocol/gen/go/codex/remote/v1"
)

func pendingEvent(codexID string, pending *remotev1.PendingRequest) *remotev1.Event {
	return &remotev1.Event{CodexId: codexID, Event: &remotev1.Event_PendingRequestUpdated{PendingRequestUpdated: &remotev1.PendingRequestUpdated{Request: pending}}}
}

func TestRenderPendingApprovalShowsOnlyAllowedDecisionAndExplicitCodex(t *testing.T) {
	event := pendingEvent("codex-b", &remotev1.PendingRequest{Request: &remotev1.PendingRequest_Approval{Approval: &remotev1.Approval{ApprovalId: "a1", Status: remotev1.ApprovalStatus_APPROVAL_STATUS_PENDING, AllowedDecisions: []remotev1.ApprovalDecision{remotev1.ApprovalDecision_APPROVAL_DECISION_DENY}}}})
	var out bytes.Buffer
	renderEvent(&out, event)
	text := out.String()
	if !strings.Contains(text, "approve codex-b a1 deny") {
		t.Fatalf("missing explicit allowed command: %s", text)
	}
	if strings.Contains(text, "allow-for-session") {
		t.Fatalf("invented disallowed decision: %s", text)
	}
}

func TestRenderApprovalPrintsEachAllowedDecisionAsExecutableCommand(t *testing.T) {
	event := pendingEvent("c", &remotev1.PendingRequest{Request: &remotev1.PendingRequest_Approval{Approval: &remotev1.Approval{ApprovalId: "a", Status: remotev1.ApprovalStatus_APPROVAL_STATUS_PENDING, AllowedDecisions: []remotev1.ApprovalDecision{remotev1.ApprovalDecision_APPROVAL_DECISION_ALLOW, remotev1.ApprovalDecision_APPROVAL_DECISION_DENY}}}})
	var out bytes.Buffer
	renderEvent(&out, event)
	text := out.String()
	if !strings.Contains(text, "reply: approve c a allow\n") || !strings.Contains(text, "reply: approve c a deny\n") {
		t.Fatalf("missing executable commands: %s", text)
	}
	if strings.Contains(text, "allow|deny") {
		t.Fatalf("printed non-executable combined command: %s", text)
	}
}

func TestRenderResolvedPendingHasNoReplyPrompt(t *testing.T) {
	cases := []*remotev1.PendingRequest{
		{Request: &remotev1.PendingRequest_Approval{Approval: &remotev1.Approval{ApprovalId: "a", Status: remotev1.ApprovalStatus_APPROVAL_STATUS_ALLOWED, AllowedDecisions: []remotev1.ApprovalDecision{remotev1.ApprovalDecision_APPROVAL_DECISION_ALLOW}}}},
		{Request: &remotev1.PendingRequest_UserInput{UserInput: &remotev1.UserInputRequestState{UserInputRequestId: "u", Resolved: true}}},
	}
	for _, pending := range cases {
		var out bytes.Buffer
		renderEvent(&out, pendingEvent("c", pending))
		if strings.Contains(out.String(), "reply:") {
			t.Fatalf("resolved request remained actionable: %s", out.String())
		}
	}
}
