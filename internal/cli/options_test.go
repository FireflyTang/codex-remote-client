package cli

import (
	"bytes"
	"testing"
	"time"
)

func TestParseDefaultsToShell(t *testing.T) {
	inv, err := Parse([]string{"--host", "devbox"}, new(bytes.Buffer))
	if err != nil {
		t.Fatal(err)
	}
	if inv.Command != "shell" || inv.Options.Host != "devbox" || inv.Options.Deadline != 30*time.Second {
		t.Fatalf("unexpected invocation: %+v", inv)
	}
}

func TestParseRequiresHostOutsideDirectMode(t *testing.T) {
	if _, err := Parse([]string{"get-host"}, new(bytes.Buffer)); err == nil {
		t.Fatal("expected missing Host error")
	}
	if _, err := Parse([]string{"--direct-url", "ws://127.0.0.1:1/connect", "get-host"}, new(bytes.Buffer)); err != nil {
		t.Fatal(err)
	}
}

func TestParseRejectsHostAndDirectModeTogether(t *testing.T) {
	if _, err := Parse([]string{"--host", "devbox", "--direct-url", "ws://127.0.0.1:1/connect", "get-host"}, new(bytes.Buffer)); err == nil {
		t.Fatal("accepted ambiguous connection route")
	}
}

func TestParseDefaultShellStillValidatesConnectionAndDeadline(t *testing.T) {
	if _, err := Parse(nil, new(bytes.Buffer)); err == nil {
		t.Fatal("default shell accepted no Host")
	}
	if _, err := Parse([]string{"--host", "devbox", "--deadline", "0s"}, new(bytes.Buffer)); err == nil {
		t.Fatal("default shell accepted zero deadline")
	}
}

func TestPrepareAppliesExplicitRequestIDBeforeNetwork(t *testing.T) {
	inv, err := Parse([]string{"--host", "devbox", "--rpc-request-id", "retry-42", "start-turn", "--codex-id", "c", "--text", "again"}, new(bytes.Buffer))
	if err != nil {
		t.Fatal(err)
	}
	prepared, err := Prepare(inv, new(bytes.Buffer))
	if err != nil {
		t.Fatal(err)
	}
	if prepared.Request.GetRequestId() != "retry-42" {
		t.Fatalf("request id=%q", prepared.Request.GetRequestId())
	}
}

func TestPrepareRetainsDownloadOutputFileBeforeNetwork(t *testing.T) {
	inv, err := Parse([]string{"--host", "devbox", "download-workspace-entry", "--codex-id", "c", "--path", "remote.bin", "--output-file=/tmp/local.bin"}, new(bytes.Buffer))
	if err != nil {
		t.Fatal(err)
	}
	prepared, err := Prepare(inv, new(bytes.Buffer))
	if err != nil || prepared.OutputFile != "/tmp/local.bin" || prepared.Request.GetDownloadWorkspaceEntry() == nil {
		t.Fatalf("prepared=%+v err=%v", prepared, err)
	}
}
