package blackbox_test

import (
	"bufio"
	"bytes"
	"context"
	"os"
	"os/exec"
	"syscall"
	"testing"
	"time"
)

func TestIdleShellsExitPromptlyOnSignalsWithoutStdinEOF(t *testing.T) {
	tests := []struct {
		name   string
		json   bool
		signal syscall.Signal
	}{
		{"human-sigterm", false, syscall.SIGTERM},
		{"json-sigterm", true, syscall.SIGTERM},
		{"human-sigint", false, syscall.SIGINT},
		{"json-sigint", true, syscall.SIGINT},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			resetFixture(t)
			ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
			defer cancel()
			args := []string{"--direct-url", target(t), "--state-dir", t.TempDir(), "--client-id", "signal-" + tt.name}
			if tt.json {
				args = append(args, "--json")
			}
			args = append(args, "shell")
			cmd := exec.CommandContext(ctx, binary(t), args...)
			cmd.Env = append(os.Environ(), "NO_PROXY=127.0.0.1,localhost", "no_proxy=127.0.0.1,localhost")
			stdin, err := cmd.StdinPipe()
			if err != nil {
				t.Fatal(err)
			}
			// Keep stdin open and deliberately send no input. Closing it would hide
			// the blocked-Scanner shutdown regression this test guards.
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
				t.Fatalf("shell did not finish connecting: %s", stderr.String())
			}
			firstLine := scanner.Text()
			waitFixtureConnections(t, 1)
			started := time.Now()
			if err := cmd.Process.Signal(tt.signal); err != nil {
				t.Fatal(err)
			}
			waited := make(chan error, 1)
			go func() { waited <- cmd.Wait() }()
			select {
			case err := <-waited:
				if err != nil {
					t.Fatalf("shell did not shut down cleanly after %s: %v\nfirst stdout=%q\nstderr=%q", tt.signal, err, firstLine, stderr.String())
				}
			case <-time.After(2 * time.Second):
				_ = cmd.Process.Kill()
				<-waited
				t.Fatalf("idle %s shell ignored %s with stdin still open", tt.name, tt.signal)
			}
			if elapsed := time.Since(started); elapsed >= 2*time.Second {
				t.Fatalf("idle %s shell %s exit took %s", tt.name, tt.signal, elapsed)
			}
			// Only now may the harness close its pipe.
			_ = stdin.Close()
			waitFixtureConnections(t, 0)
		})
	}
}

func waitFixtureConnections(t *testing.T, want int) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if got := int(number(fixtureStats(t)["connections"])); got == want {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("fixture active connections=%v, want %d", fixtureStats(t)["connections"], want)
}
