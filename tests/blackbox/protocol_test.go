package blackbox_test

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestDirectModeRejectsNonLoopback(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, binary(t), "--direct-url", "ws://192.0.2.10/connect", "--state-dir", t.TempDir(), "get-host")
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err := cmd.Run()
	if err == nil {
		t.Fatal("non-loopback direct transport unexpectedly succeeded")
	}
	if stdout.Len() != 0 || !strings.Contains(stderr.String(), "restricted to loopback") {
		t.Fatalf("unexpected rejection contract: stdout=%q stderr=%q", stdout.String(), stderr.String())
	}
}

func TestMissingSubprotocolIsRejected(t *testing.T) {
	url := startFixtureMode(t, "no-subprotocol")
	assertConnectFailure(t, url, "subprotocol")
}

func TestInvalidProtoJSONFromHostIsRejected(t *testing.T) {
	url := startFixtureMode(t, "invalid-frame")
	assertConnectFailure(t, url, "decode")
}

func TestBinaryProtocolFrameFromHostIsRejected(t *testing.T) {
	url := startFixtureMode(t, "binary-frame")
	assertConnectFailure(t, url, "text")
}

func assertConnectFailure(t *testing.T, url, want string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, binary(t), "--direct-url", url, "--state-dir", t.TempDir(), "--json", "get-host")
	cmd.Env = append(os.Environ(), "NO_PROXY=127.0.0.1,localhost", "no_proxy=127.0.0.1,localhost")
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err := cmd.Run()
	if err == nil {
		t.Fatalf("malformed Host mode unexpectedly succeeded: stdout=%q stderr=%q", stdout.String(), stderr.String())
	}
	if stdout.Len() != 0 || !strings.Contains(strings.ToLower(stderr.String()), strings.ToLower(want)) {
		t.Fatalf("unexpected failure contract; want %q: stdout=%q stderr=%q", want, stdout.String(), stderr.String())
	}
}

func startFixtureMode(t *testing.T, mode string) string {
	t.Helper()
	fake := os.Getenv("CODEX_REMOTE_CLIENT_BLACKBOX_FAKE_BIN")
	if fake == "" {
		t.Skip("CODEX_REMOTE_CLIENT_BLACKBOX_FAKE_BIN is unset")
	}
	dir := t.TempDir()
	address := filepath.Join(dir, "address")
	cmd := exec.Command(fake, "--listen", "127.0.0.1:0", "--address-file", address, "--mode", mode)
	var log bytes.Buffer
	cmd.Stdout, cmd.Stderr = &log, &log
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if cmd.Process != nil {
			_ = cmd.Process.Signal(os.Interrupt)
		}
		_ = cmd.Wait()
	})
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if data, err := os.ReadFile(address); err == nil && strings.TrimSpace(string(data)) != "" {
			return strings.TrimSpace(string(data))
		}
		if cmd.ProcessState != nil && cmd.ProcessState.Exited() {
			t.Fatalf("fixture %s exited early: %s", mode, log.String())
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("fixture %s did not publish address: %s", mode, log.String())
	return ""
}
