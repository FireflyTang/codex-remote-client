package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/FireflyTang/codex-remote-client/internal/cli"
	clientpkg "github.com/FireflyTang/codex-remote-client/internal/client"
	"github.com/FireflyTang/codex-remote-client/internal/tailnet"
	"github.com/FireflyTang/codex-remote-client/internal/transport"
)

const version = "0.1.0-demo"

func main() { os.Exit(run(os.Args[1:], os.Stdin, os.Stdout, os.Stderr)) }

func run(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	inv, err := cli.Parse(args, stderr)
	if errors.Is(err, flag.ErrHelp) {
		return 0
	}
	if err != nil {
		fmt.Fprintf(stderr, "codex-remote-client: %v\n", err)
		return 2
	}
	if inv.Command == "help" {
		cli.PrintUsage(stdout)
		return 0
	}
	prepared, err := cli.Prepare(inv, stderr)
	if errors.Is(err, flag.ErrHelp) {
		return 0
	}
	if err != nil {
		fmt.Fprintf(stderr, "codex-remote-client: %v\n", err)
		return 2
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	stateDir := inv.Options.StateDir
	if stateDir == "" {
		stateDir, err = defaultStateDir()
		if err != nil {
			fmt.Fprintf(stderr, "state directory: %v\n", err)
			return 1
		}
	}
	clientID := inv.Options.ClientID
	if clientID == "" {
		clientID, err = persistentClientID(stateDir)
		if err != nil {
			fmt.Fprintf(stderr, "client ID: %v\n", err)
			return 1
		}
	}
	clientRunID, err := randomID("run-")
	if err != nil {
		fmt.Fprintf(stderr, "client run ID: %v\n", err)
		return 1
	}

	var closeTailnet func() error
	var dial clientpkg.DialFunc
	if inv.Options.DirectURL != "" {
		fmt.Fprintf(stderr, "Development direct mode: %s (embedded Tailnet is bypassed explicitly)\n", inv.Options.DirectURL)
		dial = func(ctx context.Context) (transport.Connection, error) {
			return transport.Dial(ctx, transport.Config{Endpoint: inv.Options.DirectURL, DirectLoopback: true})
		}
		closeTailnet = func() error { return nil }
	} else {
		hostname := "codex-client-" + hostnameID(clientID)
		authKey := ""
		if inv.Options.AuthKeyEnv != "" {
			authKey = os.Getenv(inv.Options.AuthKeyEnv)
		}
		svc, newErr := tailnet.New(tailnet.Config{Hostname: hostname, StateDir: filepath.Join(stateDir, "tsnet"), AuthKey: authKey, OnAuthURL: func(url string) {
			fmt.Fprintf(stderr, "\nTailscale login required. Open this URL in a browser:\n%s\n\n", url)
		}})
		if newErr != nil {
			fmt.Fprintf(stderr, "configure embedded Tailnet: %v\n", newErr)
			return 1
		}
		fmt.Fprintf(stderr, "Starting embedded Tailscale node %q...\n", hostname)
		if err := svc.StartAndWait(ctx); err != nil {
			_ = svc.Close()
			fmt.Fprintf(stderr, "embedded Tailnet: %v\n", err)
			return 1
		}
		status := svc.Status()
		fmt.Fprintf(stderr, "Tailnet ready")
		if len(status.TailnetIPs) != 0 {
			fmt.Fprintf(stderr, " (%v)", status.TailnetIPs)
		}
		fmt.Fprintln(stderr)
		dial = func(ctx context.Context) (transport.Connection, error) {
			return transport.Dial(ctx, transport.Config{Endpoint: inv.Options.Host, DialContext: svc.DialContext})
		}
		closeTailnet = svc.Close
	}
	defer func() {
		if err := closeTailnet(); err != nil {
			fmt.Fprintf(stderr, "close embedded Tailnet: %v\n", err)
		}
	}()

	core, err := clientpkg.New(clientpkg.Config{ClientID: clientID, ClientRunID: clientRunID, ClientName: "codex-remote-linux", ClientVersion: version, Dial: dial})
	if err != nil {
		fmt.Fprintf(stderr, "create client: %v\n", err)
		return 1
	}
	defer func() { _ = core.Close() }()
	fmt.Fprintln(stderr, "Connecting to Codex Remote Host...")
	if err := core.Connect(ctx); err != nil {
		fmt.Fprintf(stderr, "connect: %v\n", err)
		return 1
	}
	if hello := core.ServerHello(); hello != nil {
		fmt.Fprintf(stderr, "Connected: Host %s, runtime %s, protocol %d.%d.%d\n", hello.GetHostId(), hello.GetRuntime().GetStatus(), hello.GetProtocolVersion().GetMajor(), hello.GetProtocolVersion().GetMinor(), hello.GetProtocolVersion().GetPatch())
	}

	runner := &cli.Runner{Client: core, Deadline: inv.Options.Deadline, JSON: inv.Options.JSON, Stdout: stdout, Stderr: stderr, Changes: core.Changes()}
	switch inv.Command {
	case "shell":
		err = runner.Shell(ctx, stdin, prepared.ShellJSON)
	case "watch":
		err = runner.WatchRequest(ctx, prepared.Request)
	default:
		err = runner.ExecutePrepared(ctx, prepared.Request, prepared.OutputFile)
	}
	if err != nil {
		fmt.Fprintf(stderr, "codex-remote-client: %v\n", err)
		return 1
	}
	return 0
}

func defaultStateDir() (string, error) {
	if base := os.Getenv("XDG_STATE_HOME"); base != "" {
		return filepath.Join(base, "codex-remote-client"), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".local", "state", "codex-remote-client"), nil
}

func persistentClientID(stateDir string) (string, error) {
	if err := os.MkdirAll(stateDir, 0o700); err != nil {
		return "", err
	}
	path := filepath.Join(stateDir, "client-id")
	if data, err := os.ReadFile(path); err == nil {
		value := strings.TrimSpace(string(data))
		if value == "" {
			return "", errors.New("persisted client-id is empty")
		}
		return value, nil
	} else if !os.IsNotExist(err) {
		return "", err
	}
	value, err := randomID("client-")
	if err != nil {
		return "", err
	}
	if err := os.WriteFile(path, []byte(value+"\n"), 0o600); err != nil {
		return "", err
	}
	return value, nil
}

func randomID(prefix string) (string, error) {
	var data [16]byte
	if _, err := rand.Read(data[:]); err != nil {
		return "", err
	}
	return prefix + hex.EncodeToString(data[:]), nil
}
func hostnameID(id string) string {
	id = strings.ToLower(strings.TrimPrefix(id, "client-"))
	var out strings.Builder
	for _, ch := range id {
		if ch >= 'a' && ch <= 'z' || ch >= '0' && ch <= '9' {
			out.WriteRune(ch)
		} else if out.Len() > 0 && !strings.HasSuffix(out.String(), "-") {
			out.WriteByte('-')
		}
		if out.Len() == 20 {
			break
		}
	}
	value := strings.Trim(out.String(), "-")
	if value == "" {
		return "client"
	}
	return value
}
