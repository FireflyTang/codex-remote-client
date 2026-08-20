package blackbox_test

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"testing"
	"time"
)

func TestJSONShellCloseCancelsInflightRPCPromptly(t *testing.T) {
	url := startFixtureMode(t, "normal")
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	args := []string{"--direct-url", url, "--state-dir", t.TempDir(), "--deadline", "6s", "--client-id", "close-inflight", "--json", "shell"}
	cmd := exec.CommandContext(ctx, binary(t), args...)
	cmd.Env = append(os.Environ(), "NO_PROXY=127.0.0.1,localhost", "no_proxy=127.0.0.1,localhost")
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	scanner := bufio.NewScanner(stdout)
	if !scanner.Scan() {
		t.Fatalf("missing initial shell connection: %s", stderr.String())
	}
	_ = json.NewEncoder(stdin).Encode(map[string]any{"op": "rpc", "requestId": "blocked-request", "type": "getHost", "payload": map[string]any{}})
	start := time.Now()
	_ = json.NewEncoder(stdin).Encode(map[string]any{"op": "close"})
	_ = stdin.Close()
	if err := cmd.Wait(); err != nil {
		t.Fatalf("shell close failed: %v: %s", err, stderr.String())
	}
	if elapsed := time.Since(start); elapsed >= 2*time.Second {
		t.Fatalf("shell close waited for inflight RPC: %s", elapsed)
	}
}

func TestJSONShellReconnectHasOneFinalConnected(t *testing.T) {
	resetFixture(t)
	p := startJSONShell(t)
	adminPost(t, "/admin/disconnect")
	p.next(t, func(line map[string]any) bool { return line["kind"] == "connection" && line["state"] == "disconnected" })
	p.send(map[string]any{"op": "reconnect"})
	connected := 0
	deadline := time.NewTimer(750 * time.Millisecond)
	defer deadline.Stop()
	for {
		select {
		case line, ok := <-p.lines:
			if !ok {
				t.Fatal("shell closed during reconnect")
			}
			if line["kind"] == "connection" && line["state"] == "connected" {
				connected++
			}
		case <-deadline.C:
			if connected != 1 {
				t.Fatalf("reconnect emitted %d final connected states, want exactly 1", connected)
			}
			return
		}
	}
}
