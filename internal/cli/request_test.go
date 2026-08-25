package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	remotev1 "github.com/FireflyTang/codex-remote-protocol/gen/go/codex/remote/v1"
)

func TestBuildAllProtocolRequests(t *testing.T) {
	answerFile := filepath.Join(t.TempDir(), "answers.json")
	contentFile := filepath.Join(t.TempDir(), "content.bin")
	if err := os.WriteFile(answerFile, []byte(`[{"questionId":"q1","selectedOptionIds":["yes"]}]`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(contentFile, []byte("content"), 0o600); err != nil {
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
		{"unmanage-codex", []string{"--codex-id", "c1"}}, {"rename-codex", []string{"--codex-id", "c1", "--title", "renamed"}}, {"forget-codex", []string{"--codex-id", "c1"}}, {"get-workspace", []string{"--codex-id", "c1"}}, {"list-workspace-entries", []string{"--codex-id", "c1", "--directory", "src"}},
		{"read-workspace-text-file", []string{"--codex-id", "c1", "--path", "README.md"}}, {"write-workspace-text-file", []string{"--codex-id", "c1", "--path", "README.md", "--text", "hello", "--condition", "upsert", "--expected-quiescence-token", "quiet"}},
		{"upload-workspace-entry", []string{"--codex-id", "c1", "--destination", "asset.bin", "--content-file", contentFile, "--kind", "file", "--expected-quiescence-token", "quiet"}}, {"download-workspace-entry", []string{"--codex-id", "c1", "--path", "asset.bin", "--output-file", filepath.Join(t.TempDir(), "out.bin")}},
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

func TestWorkspaceMutationPreconditions(t *testing.T) {
	for _, tc := range []struct {
		name string
		args []string
	}{
		{"missing-token", []string{"--codex-id", "c", "--path", "f", "--text", "x"}},
		{"create-revision", []string{"--codex-id", "c", "--path", "f", "--text", "x", "--condition", "create-only", "--expected-revision", "r", "--expected-quiescence-token", "q"}},
		{"replace-no-revision", []string{"--codex-id", "c", "--path", "f", "--text", "x", "--condition", "replace-only", "--expected-quiescence-token", "q"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := BuildRequest("write-workspace-text-file", tc.args, new(bytes.Buffer)); err == nil {
				t.Fatal("expected precondition error")
			}
		})
	}
	request, err := BuildRequest("write-workspace-text-file", []string{"--codex-id", "c", "--path", "f", "--text", "x", "--condition", "replace-only", "--expected-revision", "r", "--expected-quiescence-token", "q"}, new(bytes.Buffer))
	if err != nil || request.GetWriteWorkspaceTextFile() == nil {
		t.Fatalf("request=%v err=%v", request, err)
	}
}

func TestWorkspaceUploadUsesOnlyQuiescenceToken(t *testing.T) {
	content := filepath.Join(t.TempDir(), "upload.bin")
	if err := os.WriteFile(content, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	args := []string{"--codex-id", "c", "--destination", "target", "--content-file", content, "--expected-quiescence-token", "q"}
	request, err := BuildRequest("upload-workspace-entry", args, new(bytes.Buffer))
	if err != nil || request.GetUploadWorkspaceEntry().GetExpectedQuiescenceToken() != "q" {
		t.Fatalf("request=%+v err=%v", request, err)
	}
	if _, err := BuildRequest("upload-workspace-entry", append(args, "--condition", "upsert"), new(bytes.Buffer)); err == nil {
		t.Fatal("upload condition was accepted")
	}
	if _, err := BuildRequest("upload-workspace-entry", []string{"--codex-id", "c", "--destination", "target", "--content-file", content}, new(bytes.Buffer)); err == nil {
		t.Fatal("upload without token was accepted")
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
