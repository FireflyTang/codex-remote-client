package blackbox_test

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"sync"
	"testing"
	"time"
)

type shellProcess struct {
	t      *testing.T
	cancel context.CancelFunc
	cmd    *exec.Cmd
	stdin  io.WriteCloser
	lines  chan map[string]any
	mu     sync.Mutex
	stderr bytes.Buffer
}

func startJSONShell(t *testing.T) *shellProcess {
	return startJSONShellAt(t, target(t), 3*time.Second)
}

func startJSONShellAt(t *testing.T, url string, deadline time.Duration) *shellProcess {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	args := []string{"--direct-url", url, "--state-dir", t.TempDir(), "--deadline", deadline.String(), "--client-id", "blackbox-shell", "--json", "shell"}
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
	p := &shellProcess{t: t, cancel: cancel, cmd: cmd, stdin: stdin, lines: make(chan map[string]any, 128)}
	cmd.Stderr = &p.stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	go func() {
		defer close(p.lines)
		scanner := bufio.NewScanner(stdout)
		scanner.Buffer(make([]byte, 4096), 8<<20)
		for scanner.Scan() {
			var line map[string]any
			if err := json.Unmarshal(scanner.Bytes(), &line); err != nil {
				line = map[string]any{"kind": "invalid-json", "raw": scanner.Text(), "error": err.Error()}
			}
			p.lines <- line
		}
	}()
	t.Cleanup(p.stop)
	connected := p.next(t, func(line map[string]any) bool { return line["kind"] == "connection" && line["state"] == "connected" })
	if connected["serverHello"] == nil {
		t.Fatalf("initial connection notification has no ServerHello: %#v", connected)
	}
	return p
}

func (p *shellProcess) send(value any) {
	p.t.Helper()
	p.mu.Lock()
	defer p.mu.Unlock()
	if err := json.NewEncoder(p.stdin).Encode(value); err != nil {
		p.t.Fatalf("write shell input: %v", err)
	}
}

func (p *shellProcess) next(t *testing.T, match func(map[string]any) bool) map[string]any {
	t.Helper()
	deadline := time.NewTimer(6 * time.Second)
	defer deadline.Stop()
	for {
		select {
		case line, ok := <-p.lines:
			if !ok {
				t.Fatalf("shell stdout closed; stderr:\n%s", p.stderr.String())
			}
			if line["kind"] == "invalid-json" {
				t.Fatalf("invalid shell JSON: %#v", line)
			}
			if match(line) {
				return line
			}
		case <-deadline.C:
			t.Fatalf("timed out waiting for shell output; stderr:\n%s", p.stderr.String())
		}
	}
}

func (p *shellProcess) stop() {
	p.mu.Lock()
	if p.stdin != nil {
		_ = json.NewEncoder(p.stdin).Encode(map[string]any{"op": "close"})
		_ = p.stdin.Close()
		p.stdin = nil
	}
	p.mu.Unlock()
	done := make(chan error, 1)
	go func() { done <- p.cmd.Wait() }()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		p.cancel()
		<-done
	}
	p.cancel()
}

func TestShellConcurrentOutOfOrderResponses(t *testing.T) {
	resetFixture(t)
	p := startJSONShell(t)
	p.send(map[string]any{"op": "rpc", "requestId": "slow-request", "type": "getHost", "payload": map[string]any{}})
	p.send(map[string]any{"op": "rpc", "requestId": "fast-request", "type": "listCodexes", "payload": map[string]any{}})
	first := p.next(t, func(line map[string]any) bool { return line["kind"] == "response" })
	second := p.next(t, func(line map[string]any) bool { return line["kind"] == "response" })
	if first["requestId"] != "fast-request" || second["requestId"] != "slow-request" {
		t.Fatalf("responses were not correlated out of order: first=%#v second=%#v", first, second)
	}
}

func TestShellRequestIDReuse(t *testing.T) {
	resetFixture(t)
	p := startJSONShell(t)
	request := map[string]any{"op": "rpc", "requestId": "stable-create", "type": "createCodex", "payload": map[string]any{"cwd": "/work/demo", "title": "one"}}
	p.send(request)
	first := p.next(t, responseFor("stable-create"))
	p.send(request)
	second := p.next(t, responseFor("stable-create"))
	if !containsJSONBool(second, "deduplicated", true) {
		t.Fatalf("same request ID/payload was not reported as deduplicated: first=%#v second=%#v", first, second)
	}
	p.send(map[string]any{"op": "rpc", "requestId": "stable-create", "type": "createCodex", "payload": map[string]any{"cwd": "/work/changed", "title": "two"}})
	conflict := p.next(t, func(line map[string]any) bool { return line["requestId"] == "stable-create" && line["kind"] == "error" })
	if !strings.Contains(fmt.Sprint(conflict["error"]), "conflict") {
		t.Fatalf("changed payload did not surface conflict: %#v", conflict)
	}
}

func TestShellRenameAndForgetResponsesAreCorrelatedAndDeduplicated(t *testing.T) {
	resetFixture(t)
	p := startJSONShell(t)
	rename := map[string]any{"op": "rpc", "requestId": "rename-codex", "type": "renameCodex", "payload": map[string]any{"codexId": "codex-1", "title": "Renamed through NDJSON"}}
	forget := map[string]any{"op": "rpc", "requestId": "forget-codex", "type": "forgetCodex", "payload": map[string]any{"codexId": "codex-1"}}
	p.send(rename)
	p.send(forget)
	var renamed, forgotten map[string]any
	for range 2 {
		line := p.next(t, func(line map[string]any) bool { return line["kind"] == "response" })
		switch line["requestId"] {
		case "rename-codex":
			renamed = line
		case "forget-codex":
			forgotten = line
		default:
			t.Fatalf("unexpected NDJSON response association: %#v", line)
		}
	}
	if nested(renamed, "response", "renameCodex", "codex", "codexId") != "codex-1" || nested(renamed, "response", "renameCodex", "codex", "title") != "Renamed through NDJSON" {
		t.Fatalf("rename response did not preserve request association: %#v", renamed)
	}
	if nested(forgotten, "response", "forgetCodex", "codexId") != "codex-1" {
		t.Fatalf("forget response did not preserve request association: %#v", forgotten)
	}
	p.send(rename)
	replay := p.next(t, responseFor("rename-codex"))
	if !containsJSONBool(replay, "deduplicated", true) {
		t.Fatalf("identical rename replay was not deduplicated: %#v", replay)
	}
}

func TestShellReconnectAndWatchResume(t *testing.T) {
	resetFixture(t)
	p := startJSONShell(t)
	p.send(map[string]any{"op": "rpc", "requestId": "watch", "type": "watchCodex", "payload": map[string]any{"codexId": "codex-1"}})
	p.next(t, responseFor("watch"))
	for seq := 1; seq <= 9; seq++ {
		line := p.next(t, func(line map[string]any) bool { return line["kind"] == "event" })
		if got := int(number(nested(line, "event", "eventSeq"))); got != seq {
			t.Fatalf("event seq=%d, want %d", got, seq)
		}
	}
	p.send(map[string]any{"op": "state", "codexId": "codex-1"})
	before := p.next(t, func(line map[string]any) bool { return line["kind"] == "state" })
	if got := int(number(nested(before, "currentView", "headEventSeq"))); got != 9 {
		t.Fatalf("pre-disconnect reducer head=%d, want 9: %#v", got, before)
	}

	adminPost(t, "/admin/disconnect")
	p.next(t, func(line map[string]any) bool { return line["kind"] == "connection" && line["state"] == "disconnected" })
	p.send(map[string]any{"op": "reconnect"})
	p.next(t, func(line map[string]any) bool { return line["kind"] == "connection" && line["state"] == "connected" })
	p.send(map[string]any{"op": "state", "codexId": "codex-1"})
	after := p.next(t, func(line map[string]any) bool { return line["kind"] == "state" })
	if got := int(number(nested(after, "currentView", "headEventSeq"))); got != 9 {
		t.Fatalf("reconnect lost reducer state: head=%d: %#v", got, after)
	}
	adminPost(t, "/admin/emit")
	live := p.next(t, func(line map[string]any) bool { return line["kind"] == "event" })
	if got := int(number(nested(live, "event", "eventSeq"))); got != 10 {
		t.Fatalf("live event after reconnect=%d, want 10: %#v", got, live)
	}
}

func TestShellReconnectAfterHostRestartResets(t *testing.T) {
	resetFixture(t)
	p := startJSONShell(t)
	p.send(map[string]any{"op": "rpc", "requestId": "watch-restart", "type": "watchCodex", "payload": map[string]any{"codexId": "codex-1"}})
	p.next(t, responseFor("watch-restart"))
	for seq := 1; seq <= 9; seq++ {
		p.next(t, func(line map[string]any) bool { return line["kind"] == "event" })
	}
	adminPost(t, "/admin/restart")
	p.next(t, func(line map[string]any) bool { return line["kind"] == "connection" && line["state"] == "disconnected" })
	p.send(map[string]any{"op": "reconnect"})
	connected := p.next(t, func(line map[string]any) bool {
		return line["kind"] == "connection" && line["state"] == "connected" && line["serverHello"] != nil
	})
	if nested(connected, "serverHello", "hostRunId") == "fake-host-run-1" {
		t.Fatalf("Host restart did not change hostRunId: %#v", connected)
	}
	p.send(map[string]any{"op": "state", "codexId": "codex-1"})
	state := p.next(t, func(line map[string]any) bool { return line["kind"] == "state" })
	if got := nested(state, "currentView", "completeness", "reason"); got != "host-restart-reset" {
		t.Fatalf("cross-run rewatch did not replace state with RESET view: %#v", state)
	}
}

func TestLargeFrameCompleteness(t *testing.T) {
	resetFixture(t)
	p := startJSONShell(t)
	p.send(map[string]any{"op": "rpc", "requestId": "watch-large", "type": "watchCodex", "payload": map[string]any{"codexId": "codex-1"}})
	p.next(t, responseFor("watch-large"))
	for seq := 1; seq <= 9; seq++ {
		p.next(t, func(line map[string]any) bool { return line["kind"] == "event" })
	}
	adminPost(t, "/admin/emit-large")
	large := p.next(t, func(line map[string]any) bool { return line["kind"] == "event" })
	data, _ := json.Marshal(large)
	if len(data) < 200_000 {
		t.Fatalf("fixture did not deliver a genuinely large frame: %d bytes", len(data))
	}
	if got := nested(large, "event", "completeness", "reason"); got != "fixture frame budget" {
		t.Fatalf("large event lost Completeness metadata: %#v", large)
	}
	p.send(map[string]any{"op": "state", "codexId": "codex-1"})
	state := p.next(t, func(line map[string]any) bool { return line["kind"] == "state" })
	if got := fmt.Sprint(nested(state, "currentView", "completeness", "reason")); !strings.Contains(got, "fixture frame budget") {
		t.Fatalf("reducer lost large-frame Completeness: reason=%q", got)
	}
}

func responseFor(id string) func(map[string]any) bool {
	return func(line map[string]any) bool { return line["kind"] == "response" && line["requestId"] == id }
}

func nested(value map[string]any, path ...string) any {
	var current any = value
	for _, key := range path {
		object, ok := current.(map[string]any)
		if !ok {
			return nil
		}
		current = object[key]
	}
	return current
}

func containsJSONBool(value map[string]any, key string, want bool) bool {
	data, _ := json.Marshal(value)
	needle := fmt.Sprintf(`"%s":%t`, key, want)
	return bytes.Contains(data, []byte(needle))
}

func adminPost(t *testing.T, path string) {
	t.Helper()
	admin := os.Getenv("CODEX_REMOTE_CLIENT_BLACKBOX_ADMIN")
	if admin == "" {
		t.Skip("CODEX_REMOTE_CLIENT_BLACKBOX_ADMIN is unset")
	}
	req, err := http.NewRequest(http.MethodPost, admin+path, nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := noProxyClient().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		t.Fatalf("admin %s returned %s", path, resp.Status)
	}
}

func resetFixture(t *testing.T) { adminPost(t, "/admin/reset") }
