package blackbox_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestCLIValidationAndHelpDoNotConnect(t *testing.T) {
	resetFixture(t)
	tests := []struct {
		name string
		args []string
		ok   bool
		want string
	}{
		{"missing required", []string{"start-turn", "--codex-id", "codex-1"}, false, "--text"},
		{"invalid enum", []string{"respond-approval", "--codex-id", "codex-1", "--approval-id", "approval-1", "--decision", "maybe"}, false, "--decision"},
		{"unknown command", []string{"does-not-exist"}, false, "unknown command"},
		{"conflicting routes", []string{"--host", "fake.tailnet", "get-host"}, false, "mutually exclusive"},
		{"subcommand help", []string{"create-codex", "--help"}, true, "Usage"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			before := fixtureConnectionAttempts(t)
			state := filepath.Join(t.TempDir(), "state")
			args := []string{"--direct-url", target(t), "--state-dir", state}
			args = append(args, tt.args...)
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, binary(t), args...)
			var stdout, stderr bytes.Buffer
			cmd.Stdout, cmd.Stderr = &stdout, &stderr
			err := cmd.Run()
			if tt.ok && err != nil {
				t.Fatalf("help failed: %v\nstdout=%q\nstderr=%q", err, stdout.String(), stderr.String())
			}
			if !tt.ok && err == nil {
				t.Fatalf("invalid invocation succeeded: stdout=%q stderr=%q", stdout.String(), stderr.String())
			}
			combined := stdout.String() + stderr.String()
			if !strings.Contains(combined, tt.want) {
				t.Fatalf("output does not explain %q: stdout=%q stderr=%q", tt.want, stdout.String(), stderr.String())
			}
			if after := fixtureConnectionAttempts(t); after != before {
				t.Fatalf("validation/help reached fake Host: attempts %d -> %d", before, after)
			}
			if _, err := os.Stat(filepath.Join(state, "client-id")); !os.IsNotExist(err) {
				t.Fatalf("validation/help persisted client identity before preflight: %v", err)
			}
		})
	}
}

func TestTypedSideEffectRequestIDReplayAndConflict(t *testing.T) {
	resetFixture(t)
	tests := []struct {
		command string
		same    []string
		changed []string
	}{
		{"create-codex", []string{"--cwd", "/work/demo", "--title", "one"}, []string{"--cwd", "/work/demo", "--title", "changed"}},
		{"import-session", []string{"--session-id", "session-1", "--source", "rollout"}, []string{"--session-id", "session-1", "--source", "other"}},
		{"start-turn", []string{"--codex-id", "codex-1", "--text", "one"}, []string{"--codex-id", "codex-1", "--text", "changed"}},
		{"interrupt-turn", []string{"--codex-id", "codex-1", "--turn-id", "turn-live"}, []string{"--codex-id", "codex-1", "--turn-id", "turn-other"}},
		{"respond-approval", []string{"--codex-id", "codex-1", "--approval-id", "approval-1", "--decision", "allow"}, []string{"--codex-id", "codex-1", "--approval-id", "approval-1", "--decision", "deny"}},
		{"respond-user-input", []string{"--codex-id", "codex-1", "--request-id", "input-1", "--select", "choice=a"}, []string{"--codex-id", "codex-1", "--request-id", "input-1", "--select", "choice=b"}},
		{"rename-codex", []string{"--codex-id", "codex-1", "--title", "one"}, []string{"--codex-id", "codex-1", "--title", "changed"}},
		{"forget-codex", []string{"--codex-id", "codex-1"}, []string{"--codex-id", "codex-other"}},
	}
	for index, tt := range tests {
		t.Run(tt.command, func(t *testing.T) {
			requestID := fmt.Sprintf("stable-side-effect-%d", index)
			first := runRequestID(t, target(t), requestID, tt.command, tt.same...)
			requireSuccess(t, first)
			second := runRequestID(t, target(t), requestID, tt.command, tt.same...)
			requireSuccess(t, second)
			if !strings.Contains(second.stdout, `"deduplicated":true`) {
				t.Fatalf("same request ID and payload was not deduplicated: %s", second.stdout)
			}
			changed := runRequestID(t, target(t), requestID, tt.command, tt.changed...)
			if changed.err == nil {
				t.Fatalf("changed side-effect payload succeeded: %s", changed.stdout)
			}
			if changed.stdout != "" || !strings.Contains(strings.ToLower(changed.stderr), "conflict") || !strings.Contains(changed.stderr, "request_id="+requestID) {
				t.Fatalf("conflict lost request identity or polluted stdout: stdout=%q stderr=%q", changed.stdout, changed.stderr)
			}
		})
	}
}

func TestTypedDisconnectErrorIncludesRequestID(t *testing.T) {
	url := startFixtureMode(t, "disconnect-request")
	result := runRequestID(t, url, "disconnect-visible-id", "create-codex", "--cwd", "/work/demo")
	if result.err == nil {
		t.Fatal("fixture disconnect unexpectedly succeeded")
	}
	if !strings.Contains(result.stderr, "request_id=disconnect-visible-id") {
		t.Fatalf("disconnect error lost request ID: %q", result.stderr)
	}
}

func runRequestID(t *testing.T, url, requestID, command string, args ...string) runResult {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	all := []string{"--direct-url", url, "--state-dir", t.TempDir(), "--deadline", "3s", "--client-id", "blackbox-client", "--json", "--rpc-request-id", requestID, command}
	all = append(all, args...)
	cmd := exec.CommandContext(ctx, binary(t), all...)
	cmd.Env = append(os.Environ(), "NO_PROXY=127.0.0.1,localhost", "no_proxy=127.0.0.1,localhost")
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err := cmd.Run()
	if ctx.Err() != nil {
		t.Fatalf("client timed out: %s", strings.Join(all, " "))
	}
	return runResult{stdout: stdout.String(), stderr: stderr.String(), err: err}
}

func fixtureConnectionAttempts(t *testing.T) int {
	t.Helper()
	resp, err := noProxyClient().Get(os.Getenv("CODEX_REMOTE_CLIENT_BLACKBOX_ADMIN") + "/admin/stats")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("stats returned %s", resp.Status)
	}
	var stats map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&stats); err != nil {
		t.Fatal(err)
	}
	return int(number(stats["connectionAttempts"]))
}
