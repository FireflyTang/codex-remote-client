package blackbox_test

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

func TestResolvedPendingDoesNotOfferReplyAndAllowedDecisionsAreExact(t *testing.T) {
	url := startFixtureMode(t, "pending-resolved")
	output := collectHumanWatch(t, url, "codex-1", func(text string) bool { return strings.Contains(text, "#11]") })
	if !strings.Contains(output, "approve codex-1 approval-1 allow") || !strings.Contains(output, "approve codex-1 approval-1 deny") {
		t.Fatalf("approval prompt did not render exact Host decisions:\n%s", output)
	}
	if strings.Contains(output, "allow-for-session") {
		t.Fatalf("approval prompt invented disallowed decision:\n%s", output)
	}
	if !strings.Contains(output, "answer codex-1 input-1") {
		t.Fatalf("user-input prompt lacks explicit Codex target:\n%s", output)
	}
	if got := strings.Count(output, "reply:"); got != 3 {
		t.Fatalf("resolved pending events must not offer replies; reply count=%d, want 3 unresolved actions:\n%s", got, output)
	}
}

func TestMultiCodexPromptAndExplicitReplyRouteToEventCodex(t *testing.T) {
	resetFixture(t)
	output := collectHumanWatch(t, target(t), "codex-2", func(text string) bool { return strings.Contains(text, "reply: answer codex-2 input-1") })
	if !strings.Contains(output, "reply: approve codex-2 approval-1 allow") || !strings.Contains(output, "reply: approve codex-2 approval-1 deny") || !strings.Contains(output, "reply: answer codex-2 input-1") {
		t.Fatalf("multi-Codex prompts are not explicit:\n%s", output)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	args := append(baseArgs(t, false), "shell")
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
	lines := scanLines(stdout)
	_, _ = io.WriteString(stdin, "use codex-1\n")
	waitText(t, lines, "Current Codex: codex-1")
	_, _ = io.WriteString(stdin, "watch codex-2\n")
	waitText(t, lines, "[codex-2 #7] APPROVAL approval-1")
	_, _ = io.WriteString(stdin, "approve codex-2 approval-1 allow\n")
	waitText(t, lines, "Approval approval-1")
	_, _ = io.WriteString(stdin, "quit\n")
	_ = stdin.Close()
	if err := cmd.Wait(); err != nil {
		t.Fatalf("explicit multi-Codex reply failed: %v: %s", err, stderr.String())
	}
	stats := fixtureStats(t)
	if got := nested(stats, "lastRequest", "respondApproval", "codexId"); got != "codex-2" {
		t.Fatalf("approval was routed to %v, want codex-2: %#v", got, stats["lastRequest"])
	}
}

func collectHumanWatch(t *testing.T, url, codexID string, done func(string) bool) string {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	args := []string{"--direct-url", url, "--state-dir", t.TempDir(), "--client-id", "pending-watch", "watch", "--codex-id", codexID}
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
	lines := scanLines(stdout)
	var output strings.Builder
	deadline := time.After(6 * time.Second)
	for {
		select {
		case line, ok := <-lines:
			if !ok {
				t.Fatalf("watch closed early: %s\n%s", output.String(), stderr.String())
			}
			output.WriteString(line)
			output.WriteByte('\n')
			if done(output.String()) {
				// Give multiline rendering from the matching event a chance to flush.
				time.Sleep(20 * time.Millisecond)
				cancel()
				_ = cmd.Wait()
				for line := range lines {
					output.WriteString(line)
					output.WriteByte('\n')
				}
				return output.String()
			}
		case <-deadline:
			cancel()
			_ = cmd.Wait()
			t.Fatalf("watch output condition not reached:\n%s\nstderr:%s", output.String(), stderr.String())
		}
	}
}

func scanLines(reader io.Reader) <-chan string {
	lines := make(chan string, 128)
	go func() {
		defer close(lines)
		scanner := bufio.NewScanner(reader)
		for scanner.Scan() {
			lines <- scanner.Text()
		}
	}()
	return lines
}

func waitText(t *testing.T, lines <-chan string, want string) {
	t.Helper()
	deadline := time.After(6 * time.Second)
	for {
		select {
		case line, ok := <-lines:
			if !ok {
				t.Fatalf("output closed waiting for %q", want)
			}
			if strings.Contains(line, want) {
				return
			}
		case <-deadline:
			t.Fatalf("timed out waiting for %q", want)
		}
	}
}

func fixtureStats(t *testing.T) map[string]any {
	t.Helper()
	resp, err := noProxyClient().Get(os.Getenv("CODEX_REMOTE_CLIENT_BLACKBOX_ADMIN") + "/admin/stats")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var value map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&value); err != nil {
		t.Fatal(err)
	}
	return value
}
