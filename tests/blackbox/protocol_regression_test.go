package blackbox_test

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

func TestManualWatchCursorResumesAndStreamsPartialEvent(t *testing.T) {
	url := startFixtureMode(t, "manual-resume")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	args := []string{"--direct-url", url, "--state-dir", t.TempDir(), "--client-id", "manual-watch", "--json", "watch", "--codex-id", "codex-1", "--after-event-seq", "9", "--after-host-run-id", "fake-host-run-1"}
	cmd := exec.CommandContext(ctx, binary(t), args...)
	cmd.Env = append(os.Environ(), "NO_PROXY=127.0.0.1,localhost", "no_proxy=127.0.0.1,localhost")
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
		t.Fatalf("missing Watch response: %s", stderr.String())
	}
	var response map[string]any
	if err := json.Unmarshal(scanner.Bytes(), &response); err != nil {
		t.Fatal(err)
	}
	if nested(response, "response", "watchCodex", "mode") != "WATCH_MODE_RESUMED" || int(number(nested(response, "response", "watchCodex", "replayFromEventSeq"))) != 10 {
		t.Fatalf("manual cursor did not receive valid RESUMED response: %#v", response)
	}
	if !scanner.Scan() {
		t.Fatalf("missing replay event: %s", stderr.String())
	}
	var event map[string]any
	if err := json.Unmarshal(scanner.Bytes(), &event); err != nil {
		t.Fatal(err)
	}
	if int(number(nested(event, "event", "eventSeq"))) != 10 || int(number(nested(event, "event", "itemDelta", "chunkSeq"))) != 9 || nested(event, "event", "completeness", "reason") != "fixture resumed partial" {
		t.Fatalf("manual replay lost sequence/completeness: %#v", event)
	}
	waited := make(chan error, 1)
	go func() { waited <- cmd.Wait() }()
	select {
	case err := <-waited:
		t.Fatalf("valid RESUMED watch closed unexpectedly: %v: %s", err, stderr.String())
	case <-time.After(250 * time.Millisecond):
		// Remaining connected after the replay is the contract; Watch is a
		// continuing stream, not a one-shot cursor probe.
	}
	cancel()
	<-waited
}

func TestManualWatchCursorReducerMarksPartial(t *testing.T) {
	url := startFixtureMode(t, "manual-resume")
	p := startJSONShellAt(t, url, 3*time.Second)
	p.send(map[string]any{"op": "rpc", "requestId": "manual-resume", "type": "watchCodex", "payload": map[string]any{"codexId": "codex-1", "afterEventSeq": "9", "afterHostRunId": "fake-host-run-1"}})
	p.next(t, responseFor("manual-resume"))
	p.next(t, func(line map[string]any) bool {
		return line["kind"] == "event" && int(number(nested(line, "event", "eventSeq"))) == 10
	})
	p.send(map[string]any{"op": "state", "codexId": "codex-1"})
	state := p.next(t, func(line map[string]any) bool { return line["kind"] == "state" })
	if incomplete := nested(state, "currentView", "completeness", "incomplete"); incomplete != true {
		t.Fatalf("manual RESUMED reducer was not marked incomplete: %#v", state)
	}
	if got := toString(nested(state, "currentView", "completeness", "reason")); !strings.Contains(got, "fixture resumed partial") || !strings.Contains(got, "without RESET baseline") {
		t.Fatalf("manual RESUMED reducer was not explicitly partial: %#v", state)
	}
}

func TestInvalidWatchResponsesAreProtocolErrors(t *testing.T) {
	tests := []struct {
		mode string
		args []string
	}{
		{"reset-head-mismatch", nil},
		{"resumed-invalid-range", []string{"--after-event-seq", "9", "--after-host-run-id", "fake-host-run-1"}},
	}
	for _, tt := range tests {
		t.Run(tt.mode, func(t *testing.T) {
			url := startFixtureMode(t, tt.mode)
			args := []string{"--direct-url", url, "--state-dir", t.TempDir(), "--client-id", "invalid-watch", "--json", "watch", "--codex-id", "codex-1"}
			args = append(args, tt.args...)
			result := runRaw(t, 5*time.Second, args...)
			if result.err == nil || !strings.Contains(strings.ToLower(result.stderr), "protocol") {
				t.Fatalf("invalid Watch response was not a protocol error: stdout=%q stderr=%q err=%v", result.stdout, result.stderr, result.err)
			}
		})
	}
}

func TestUnknownResponseIDIsProtocolError(t *testing.T) {
	url := startFixtureMode(t, "unknown-response")
	result := runRaw(t, 5*time.Second, "--direct-url", url, "--state-dir", t.TempDir(), "--json", "get-host")
	if result.err == nil || !strings.Contains(strings.ToLower(result.stderr), "protocol") {
		t.Fatalf("unknown response ID was not rejected: stdout=%q stderr=%q err=%v", result.stdout, result.stderr, result.err)
	}
}

func TestDuplicateResponseIDIsProtocolError(t *testing.T) {
	url := startFixtureMode(t, "duplicate-response")
	p := startJSONShellAt(t, url, 3*time.Second)
	p.send(map[string]any{"op": "rpc", "requestId": "duplicate-id", "type": "getHost", "payload": map[string]any{}})
	p.next(t, responseFor("duplicate-id"))
	disconnected := p.next(t, func(line map[string]any) bool { return line["kind"] == "connection" && line["state"] == "disconnected" })
	if !strings.Contains(strings.ToLower(strings.TrimSpace(toString(disconnected["error"]))), "protocol") {
		t.Fatalf("duplicate response did not cause explicit protocol error: %#v", disconnected)
	}
}

func TestDeadlineLateResponseIsIgnoredAndConnectionRemainsUsable(t *testing.T) {
	url := startFixtureMode(t, "normal")
	p := startJSONShellAt(t, url, 100*time.Millisecond)
	p.send(map[string]any{"op": "rpc", "requestId": "late-request", "type": "getHost", "payload": map[string]any{}})
	late := p.next(t, func(line map[string]any) bool { return line["kind"] == "error" && line["requestId"] == "late-request" })
	if !strings.Contains(strings.ToLower(toString(late["error"])), "deadline") {
		t.Fatalf("late request did not report deadline: %#v", late)
	}
	time.Sleep(450 * time.Millisecond)
	p.send(map[string]any{"op": "rpc", "requestId": "after-late", "type": "getHost", "payload": map[string]any{}})
	p.next(t, responseFor("after-late"))
}

func TestIncompleteServerHelloIsProtocolError(t *testing.T) {
	url := startFixtureMode(t, "incomplete-hello")
	result := runRaw(t, 5*time.Second, "--direct-url", url, "--state-dir", t.TempDir(), "--json", "get-host")
	if result.err == nil || !strings.Contains(strings.ToLower(result.stderr), "protocol") {
		t.Fatalf("incomplete ServerHello was not rejected: stdout=%q stderr=%q err=%v", result.stdout, result.stderr, result.err)
	}
}

func runRaw(t *testing.T, timeout time.Duration, args ...string) runResult {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, binary(t), args...)
	cmd.Env = append(os.Environ(), "NO_PROXY=127.0.0.1,localhost", "no_proxy=127.0.0.1,localhost")
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err := cmd.Run()
	if ctx.Err() != nil {
		t.Fatalf("client timed out: %v\nstdout=%q\nstderr=%q", args, stdout.String(), stderr.String())
	}
	return runResult{stdout: stdout.String(), stderr: stderr.String(), err: err}
}

func toString(value any) string {
	text, _ := value.(string)
	return text
}
