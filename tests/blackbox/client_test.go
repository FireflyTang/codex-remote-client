package blackbox_test

import (
	"bufio"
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

func binary(t *testing.T) string {
	t.Helper()
	value := os.Getenv("CODEX_REMOTE_CLIENT_BLACKBOX_BIN")
	if value == "" {
		t.Skip("run through scripts/blackbox.sh so the external client and fake Host are available")
	}
	return value
}

func target(t *testing.T) string {
	t.Helper()
	value := os.Getenv("CODEX_REMOTE_CLIENT_BLACKBOX_URL")
	if value == "" {
		t.Skip("CODEX_REMOTE_CLIENT_BLACKBOX_URL is unset")
	}
	return value
}

func baseArgs(t *testing.T, jsonOutput bool) []string {
	t.Helper()
	state := os.Getenv("CODEX_REMOTE_CLIENT_BLACKBOX_STATE")
	if state == "" {
		state = t.TempDir()
	}
	args := []string{"--direct-url", target(t), "--state-dir", state, "--deadline", "3s", "--client-id", "blackbox-client"}
	if jsonOutput {
		args = append(args, "--json")
	}
	return args
}

type runResult struct {
	stdout string
	stderr string
	err    error
}

func run(t *testing.T, jsonOutput bool, command string, args ...string) runResult {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	all := append(baseArgs(t, jsonOutput), command)
	all = append(all, args...)
	cmd := exec.CommandContext(ctx, binary(t), all...)
	cmd.Env = append(os.Environ(), "NO_PROXY=127.0.0.1,localhost", "no_proxy=127.0.0.1,localhost")
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err := cmd.Run()
	if ctx.Err() != nil {
		t.Fatalf("client timed out: %s\nstderr:\n%s", strings.Join(all, " "), stderr.String())
	}
	return runResult{stdout: stdout.String(), stderr: stderr.String(), err: err}
}

func requireSuccess(t *testing.T, result runResult) {
	t.Helper()
	if result.err != nil {
		t.Fatalf("client failed: %v\nstdout:\n%s\nstderr:\n%s", result.err, result.stdout, result.stderr)
	}
}

func responseKind(t *testing.T, raw string) (string, map[string]any) {
	t.Helper()
	if strings.Count(strings.TrimSpace(raw), "\n") != 0 {
		t.Fatalf("one-shot JSON must be exactly one document, got %q", raw)
	}
	var response map[string]any
	if err := json.Unmarshal([]byte(raw), &response); err != nil {
		t.Fatalf("decode response %q: %v", raw, err)
	}
	for _, key := range []string{"getHost", "listDirectories", "listSessionCandidates", "listCodexes", "createCodex", "importSession", "watchCodex", "unwatchCodex", "listHistory", "startTurn", "interruptTurn", "respondApproval", "respondUserInput", "unmanageCodex", "renameCodex", "forgetCodex", "getWorkspace", "listWorkspaceEntries", "readWorkspaceTextFile", "writeWorkspaceTextFile", "uploadWorkspaceEntry", "downloadWorkspaceEntry", "error"} {
		if _, ok := response[key]; ok {
			return key, response
		}
	}
	t.Fatalf("response has no protocol result: %s", raw)
	return "", nil
}

func TestDirectLoopbackGetHost(t *testing.T) {
	resetFixture(t)
	result := run(t, true, "get-host")
	requireSuccess(t, result)
	kind, response := responseKind(t, result.stdout)
	if kind != "getHost" || response["requestId"] == "" {
		t.Fatalf("unexpected response: %s", result.stdout)
	}

	admin := os.Getenv("CODEX_REMOTE_CLIENT_BLACKBOX_ADMIN")
	if admin == "" {
		return
	}
	resp, err := noProxyClient().Get(admin + "/admin/stats")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var stats struct {
		Pongs int `json:"pongs"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&stats); err != nil {
		t.Fatal(err)
	}
	if stats.Pongs == 0 {
		t.Fatal("client did not answer the fake Host protocol Ping")
	}
}

func TestHumanReadableDiscoveryFlow(t *testing.T) {
	resetFixture(t)
	tests := []struct {
		name, command string
		args          []string
		want          []string
	}{
		{"host", "get-host", nil, []string{"Fixture Host", "ready", "Capabilities"}},
		{"directories", "list-directories", []string{"--parent", "/work"}, []string{"demo", "/work/demo"}},
		{"sessions", "list-session-candidates", []string{"--cwd", "/work/demo"}, []string{"session-1", "Existing session"}},
		{"codexes", "list-codexes", nil, []string{"codex-1", "Demo Codex"}},
		{"history", "list-history", []string{"--codex-id", "codex-1"}, []string{"turn-history", "historical answer"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := run(t, false, tt.command, tt.args...)
			requireSuccess(t, result)
			for _, want := range tt.want {
				if !strings.Contains(result.stdout, want) {
					t.Fatalf("output %q does not contain %q", result.stdout, want)
				}
			}
		})
	}
}

func TestHumanInteractiveShellMainFlow(t *testing.T) {
	resetFixture(t)
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	args := append(baseArgs(t, false), "shell")
	cmd := exec.CommandContext(ctx, binary(t), args...)
	cmd.Env = append(os.Environ(), "NO_PROXY=127.0.0.1,localhost", "no_proxy=127.0.0.1,localhost")
	cmd.Stdin = strings.NewReader("status\ndirs /work\nsessions /work/demo\ncodexes\nuse codex-1\nhistory\nask hello from shell\nquit\n")
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		t.Fatalf("human shell failed: %v\nstdout:\n%s\nstderr:\n%s", err, stdout.String(), stderr.String())
	}
	for _, want := range []string{"interactive shell", "Fixture Host", "/work/demo", "session-1", "Demo Codex", "Current Codex: codex-1", "turn-history", "Turn started: turn-live"} {
		if !strings.Contains(stdout.String(), want) {
			t.Fatalf("human shell output does not contain %q:\n%s", want, stdout.String())
		}
	}
}

func TestTypedCommandMatrixJSON(t *testing.T) {
	resetFixture(t)
	answers := filepath.Join(t.TempDir(), "answers.json")
	if err := os.WriteFile(answers, []byte(`[{"questionId":"choice","selectedOptionIds":["a"],"freeFormText":"details"}]`), 0o600); err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		command string
		args    []string
		kind    string
	}{
		{"get-host", nil, "getHost"},
		{"list-directories", []string{"--parent", "/work", "--page-size", "5"}, "listDirectories"},
		{"list-session-candidates", []string{"--cwd", "/work/demo", "--page-size", "5"}, "listSessionCandidates"},
		{"list-codexes", []string{"--page-size", "5"}, "listCodexes"},
		{"create-codex", []string{"--cwd", "/work/demo", "--create-directory", "--title", "Demo"}, "createCodex"},
		{"import-session", []string{"--session-id", "session-1", "--source", "rollout"}, "importSession"},
		// watch is a streaming command and is asserted separately.
		{"unwatch", []string{"--codex-id", "codex-1"}, "unwatchCodex"},
		{"list-history", []string{"--codex-id", "codex-1", "--page-size", "5"}, "listHistory"},
		{"start-turn", []string{"--codex-id", "codex-1", "--text", "hello", "--model", "gpt-test", "--mode", "default", "--approval-policy", "on-request", "--reasoning-effort", "medium"}, "startTurn"},
		{"interrupt-turn", []string{"--codex-id", "codex-1", "--turn-id", "turn-live"}, "interruptTurn"},
		{"respond-approval", []string{"--codex-id", "codex-1", "--approval-id", "approval-1", "--decision", "allow"}, "respondApproval"},
		{"respond-user-input", []string{"--codex-id", "codex-1", "--request-id", "input-1", "--answers-json", answers}, "respondUserInput"},
		{"unmanage-codex", []string{"--codex-id", "codex-1"}, "unmanageCodex"},
		{"rename-codex", []string{"--codex-id", "codex-1", "--title", "Renamed fixture"}, "renameCodex"},
		{"forget-codex", []string{"--codex-id", "codex-1"}, "forgetCodex"},
		{"get-workspace", []string{"--codex-id", "codex-1"}, "getWorkspace"},
		{"list-workspace-entries", []string{"--codex-id", "codex-1"}, "listWorkspaceEntries"},
		{"read-workspace-text-file", []string{"--codex-id", "codex-1", "--path", "README.md"}, "readWorkspaceTextFile"},
		{"write-workspace-text-file", []string{"--codex-id", "codex-1", "--path", "notes.txt", "--text", "hello", "--expected-quiescence-token", "q-1"}, "writeWorkspaceTextFile"},
		{"upload-workspace-entry", []string{"--codex-id", "codex-1", "--destination", "upload.txt", "--content-file", answers, "--expected-quiescence-token", "q-1"}, "uploadWorkspaceEntry"},
		{"download-workspace-entry", []string{"--codex-id", "codex-1", "--path", "README.md"}, "downloadWorkspaceEntry"},
	}
	for _, tt := range tests {
		t.Run(tt.command, func(t *testing.T) {
			result := run(t, true, tt.command, tt.args...)
			requireSuccess(t, result)
			kind, _ := responseKind(t, result.stdout)
			if kind != tt.kind {
				t.Fatalf("result kind=%q, want %q: %s", kind, tt.kind, result.stdout)
			}
		})
	}
}

func TestDownloadWorkspaceEntryOutputFileUsesExactBinaryBytes(t *testing.T) {
	resetFixture(t)
	output := filepath.Join(t.TempDir(), "download.bin")
	result := run(t, true, "download-workspace-entry", "--codex-id", "codex-1", "--path", "README.md", "--output-file", output)
	requireSuccess(t, result)
	kind, response := responseKind(t, result.stdout)
	if kind != "downloadWorkspaceEntry" || response["requestId"] == "" {
		t.Fatalf("--json output must remain the terminal download response: %s", result.stdout)
	}
	data, err := os.ReadFile(output)
	if err != nil {
		t.Fatal(err)
	}
	want := []byte{0x00, 0xff, 0x80, 0x41}
	if !bytes.Equal(data, want) {
		t.Fatalf("downloaded bytes=%x, want %x", data, want)
	}
	info, err := os.Stat(output)
	if err != nil {
		t.Fatal(err)
	}
	if got := info.Mode().Perm(); got != 0o600 {
		t.Fatalf("output mode=%#o, want 0600", got)
	}
	admin := os.Getenv("CODEX_REMOTE_CLIENT_BLACKBOX_ADMIN")
	if admin == "" {
		return
	}
	responseHTTP, err := noProxyClient().Get(admin + "/admin/stats")
	if err != nil {
		t.Fatal(err)
	}
	defer responseHTTP.Body.Close()
	var stats struct {
		RequestIDs  []string                   `json:"requestIds"`
		LastRequest map[string]json.RawMessage `json:"lastRequest"`
	}
	if err := json.NewDecoder(responseHTTP.Body).Decode(&stats); err != nil {
		t.Fatal(err)
	}
	if len(stats.RequestIDs) != 1 {
		t.Fatalf("request count=%d, want exactly one: %v", len(stats.RequestIDs), stats.RequestIDs)
	}
	var request map[string]any
	if err := json.Unmarshal(stats.LastRequest["downloadWorkspaceEntry"], &request); err != nil {
		t.Fatal(err)
	}
	if request["codexId"] != "codex-1" || request["relativePath"] != "README.md" {
		t.Fatalf("download request=%#v", request)
	}
}

func TestWatchJSONStreamsCanonicalEvents(t *testing.T) {
	resetFixture(t)
	lines, stop := startWatch(t, true)
	defer stop()
	first := readLine(t, lines)
	var envelope map[string]json.RawMessage
	if err := json.Unmarshal([]byte(first), &envelope); err != nil {
		t.Fatalf("invalid first NDJSON line: %v: %s", err, first)
	}
	if string(envelope["kind"]) != `"response"` || envelope["response"] == nil || !bytes.Contains(envelope["response"], []byte(`"watchCodex"`)) {
		t.Fatalf("first line is not the Watch RESET response: %s", first)
	}

	want := map[string]bool{"codexUpdated": false, "turnUpdated": false, "itemStarted": false, "itemDelta": false, "itemUpdated": false, "itemCompleted": false, "pendingRequestUpdated": false, "warningRaised": false}
	lastSeq := 0
	for i := 0; i < 9; i++ {
		line := readLine(t, lines)
		var outer struct {
			Kind  string         `json:"kind"`
			Event map[string]any `json:"event"`
		}
		if err := json.Unmarshal([]byte(line), &outer); err != nil {
			t.Fatalf("decode event line: %v: %s", err, line)
		}
		if outer.Kind != "event" {
			t.Fatalf("kind=%q, want event: %s", outer.Kind, line)
		}
		seq := int(number(outer.Event["eventSeq"]))
		if seq != lastSeq+1 {
			t.Fatalf("event sequence=%d after %d", seq, lastSeq)
		}
		lastSeq = seq
		for key := range want {
			if _, ok := outer.Event[key]; ok {
				want[key] = true
			}
		}
	}
	for key, seen := range want {
		if !seen {
			t.Errorf("canonical event %s was not visible", key)
		}
	}
}

func TestHumanPendingPrompts(t *testing.T) {
	resetFixture(t)
	lines, stop := startWatch(t, false)
	defer stop()
	var output strings.Builder
	deadline := time.After(5 * time.Second)
	for {
		select {
		case line, ok := <-lines:
			if !ok {
				t.Fatalf("watch ended before pending prompts: %s", output.String())
			}
			output.WriteString(line)
			output.WriteByte('\n')
			text := output.String()
			if strings.Contains(text, "APPROVAL approval-1") && strings.Contains(text, "approve codex-1 approval-1 allow") && strings.Contains(text, "USER INPUT input-1") && strings.Contains(text, "answer codex-1 input-1 question=value") {
				return
			}
		case <-deadline:
			t.Fatalf("actionable prompts not rendered:\n%s", output.String())
		}
	}
}

func TestInvalidCommandExitContract(t *testing.T) {
	resetFixture(t)
	result := run(t, true, "start-turn", "--codex-id", "codex-1")
	if result.err == nil {
		t.Fatal("invalid command succeeded")
	}
	if strings.TrimSpace(result.stdout) != "" {
		t.Fatalf("machine stdout was polluted on failure: %q", result.stdout)
	}
	if !strings.Contains(result.stderr, "--text") {
		t.Fatalf("stderr does not explain the error: %q", result.stderr)
	}
}

func startWatch(t *testing.T, jsonOutput bool) (<-chan string, func()) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	args := append(baseArgs(t, jsonOutput), "watch", "--codex-id", "codex-1")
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
	lines := make(chan string, 32)
	go func() {
		defer close(lines)
		scanner := bufio.NewScanner(stdout)
		for scanner.Scan() {
			lines <- scanner.Text()
		}
	}()
	stop := func() {
		cancel()
		_ = cmd.Wait()
		if stderr.Len() != 0 && !strings.Contains(stderr.String(), "context canceled") {
			t.Logf("watch stderr: %s", stderr.String())
		}
	}
	return lines, stop
}

func readLine(t *testing.T, lines <-chan string) string {
	t.Helper()
	select {
	case line, ok := <-lines:
		if !ok {
			t.Fatal("client output closed early")
		}
		return line
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for client output")
		return ""
	}
}

func number(value any) float64 {
	switch value := value.(type) {
	case float64:
		return value
	case string:
		var result float64
		_, _ = fmt.Sscan(value, &result)
		return result
	default:
		return 0
	}
}

func noProxyClient() *http.Client {
	return &http.Client{Transport: &http.Transport{Proxy: nil}, Timeout: 3 * time.Second}
}
