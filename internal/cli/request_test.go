package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	remotev1 "github.com/FireflyTang/codex-remote-client/protocol/gen/go/codex/remote/v1"
)

func TestBuildAllThirteenRequests(t *testing.T) {
	answerFile := filepath.Join(t.TempDir(), "answers.json")
	if err := os.WriteFile(answerFile, []byte(`[{"questionId":"q1","selectedOptionIds":["yes"]}]`), 0o600); err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		command string
		args    []string
	}{
		{"get-host", nil}, {"list-directories", []string{"--parent", "/tmp"}}, {"list-session-candidates", []string{"--cwd", "/tmp"}}, {"list-codexes", nil},
		{"create-codex", []string{"--cwd", "/tmp", "--title", "demo"}}, {"import-session", []string{"--session-id", "s1"}}, {"watch", []string{"--codex-id", "c1"}}, {"unwatch", []string{"--codex-id", "c1"}},
		{"list-history", []string{"--codex-id", "c1"}}, {"start-turn", []string{"--codex-id", "c1", "--text", "hello"}}, {"interrupt-turn", []string{"--codex-id", "c1", "--turn-id", "t1"}},
		{"respond-approval", []string{"--codex-id", "c1", "--approval-id", "a1", "--decision", "allow-for-session"}}, {"respond-user-input", []string{"--codex-id", "c1", "--request-id", "u1", "--answers-json", answerFile}},
	}
	for _, test := range tests {
		t.Run(test.command, func(t *testing.T) {
			got, err := BuildRequest(test.command, test.args, new(bytes.Buffer))
			if err != nil {
				t.Fatal(err)
			}
			if got.GetRequest() == nil {
				t.Fatal("missing request oneof")
			}
		})
	}
}

func TestWatchRequiresPairedCursor(t *testing.T) {
	if _, err := BuildRequest("watch", []string{"--codex-id", "c", "--after-event-seq", "4"}, new(bytes.Buffer)); err == nil {
		t.Fatal("expected paired cursor error")
	}
	req, err := BuildRequest("watch", []string{"--codex-id", "c", "--after-event-seq", "4", "--after-host-run-id", "run"}, new(bytes.Buffer))
	if err != nil {
		t.Fatal(err)
	}
	if req.GetWatchCodex().AfterEventSeq == nil || req.GetWatchCodex().GetAfterEventSeq() != 4 {
		t.Fatalf("cursor not retained: %+v", req.GetWatchCodex())
	}
}

func TestWatchRetainsExplicitZeroCursor(t *testing.T) {
	req, err := BuildRequest("watch", []string{"--codex-id", "c", "--after-event-seq", "0", "--after-host-run-id", "run"}, new(bytes.Buffer))
	if err != nil {
		t.Fatal(err)
	}
	if req.GetWatchCodex().AfterEventSeq == nil || req.GetWatchCodex().GetAfterEventSeq() != 0 {
		t.Fatalf("zero cursor presence lost: %+v", req.GetWatchCodex())
	}
}

func TestExplicitUserInputAccumulatesOptionsAndFreeForm(t *testing.T) {
	req, err := BuildRequest("respond-user-input", []string{"--codex-id", "c", "--request-id", "u", "--select", "q1=a", "--select", "q1=b", "--free-form", "q2=hello world"}, new(bytes.Buffer))
	if err != nil {
		t.Fatal(err)
	}
	answers := req.GetRespondUserInput().GetAnswers()
	if len(answers) != 2 {
		t.Fatalf("answers=%v", answers)
	}
	if answers[0].GetQuestionId() != "q1" || len(answers[0].GetSelectedOptionIds()) != 2 {
		t.Fatalf("option answer=%+v", answers[0])
	}
	if answers[1].GetFreeFormText() != "hello world" {
		t.Fatalf("free answer=%+v", answers[1])
	}
}

func TestApprovalDecision(t *testing.T) {
	req, err := BuildRequest("respond-approval", []string{"--codex-id", "c", "--approval-id", "a", "--decision", "allow-for-session"}, new(bytes.Buffer))
	if err != nil {
		t.Fatal(err)
	}
	if req.GetRespondApproval().GetDecision() != remotev1.ApprovalDecision_APPROVAL_DECISION_ALLOW_FOR_SESSION {
		t.Fatal("decision mismatch")
	}
}
