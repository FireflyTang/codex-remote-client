package main

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"github.com/FireflyTang/codex-remote-client/internal/cli"
)

func TestHelpExitsSuccessfullyWithoutConnecting(t *testing.T) {
	var stdout, stderr bytes.Buffer
	if code := run([]string{"--help"}, bytes.NewBuffer(nil), &stdout, &stderr); code != 0 {
		t.Fatalf("code=%d stderr=%s", code, stderr.String())
	}
	if stderr.Len() == 0 {
		t.Fatal("expected flag usage")
	}
}

func TestShellJSONFlagParsing(t *testing.T) {
	prepared, err := cli.Prepare(cli.Invocation{Options: cli.Options{Host: "host"}, Command: "shell", Args: []string{"--json"}}, new(bytes.Buffer))
	if err != nil || !prepared.ShellJSON {
		t.Fatalf("prepared=%+v err=%v", prepared, err)
	}
	if _, err := cli.Prepare(cli.Invocation{Options: cli.Options{Host: "host"}, Command: "shell", Args: []string{"--bad"}}, new(bytes.Buffer)); err == nil {
		t.Fatal("expected error")
	}
}

func TestInvalidSubcommandDoesNotTouchStateOrNetwork(t *testing.T) {
	stateDir := filepath.Join(t.TempDir(), "must-not-exist")
	var stdout, stderr bytes.Buffer
	code := run([]string{"--direct-url", "ws://127.0.0.1:1/connect", "--state-dir", stateDir, "unknown"}, bytes.NewBuffer(nil), &stdout, &stderr)
	if code != 2 {
		t.Fatalf("code=%d stderr=%s", code, stderr.String())
	}
	if _, err := os.Stat(stateDir); !os.IsNotExist(err) {
		t.Fatalf("state was touched: %v", err)
	}
	if bytes.Contains(stderr.Bytes(), []byte("Connecting")) {
		t.Fatalf("network started: %s", stderr.String())
	}
}

func TestSubcommandHelpDoesNotTouchStateOrNetwork(t *testing.T) {
	stateDir := filepath.Join(t.TempDir(), "must-not-exist")
	var stdout, stderr bytes.Buffer
	code := run([]string{"--direct-url", "ws://127.0.0.1:1/connect", "--state-dir", stateDir, "start-turn", "--help"}, bytes.NewBuffer(nil), &stdout, &stderr)
	if code != 0 {
		t.Fatalf("code=%d stderr=%s", code, stderr.String())
	}
	if _, err := os.Stat(stateDir); !os.IsNotExist(err) {
		t.Fatalf("state was touched: %v", err)
	}
}

func TestHostnameIDIsSafeAndBounded(t *testing.T) {
	got := hostnameID("Client With/BAD_symbols_and_a_very_long_suffix")
	if got == "" || len(got) > 20 {
		t.Fatalf("hostname id %q", got)
	}
	for _, ch := range got {
		if !(ch >= 'a' && ch <= 'z') && !(ch >= '0' && ch <= '9') && ch != '-' {
			t.Fatalf("unsafe hostname id %q", got)
		}
	}
}
