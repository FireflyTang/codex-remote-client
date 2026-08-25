package cli

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"strings"
	"time"
)

const defaultAuthKeyEnv = "TS_AUTHKEY"

// Options configures both the production tsnet connection and the explicit
// loopback-only development seam.
type Options struct {
	Host         string
	StateDir     string
	AuthKeyEnv   string
	DirectURL    string
	Deadline     time.Duration
	ClientID     string
	RPCRequestID string
	JSON         bool
}

// Invocation is the parsed top-level command line.
type Invocation struct {
	Options Options
	Command string
	Args    []string
}

func Parse(args []string, stderr io.Writer) (Invocation, error) {
	fs := flag.NewFlagSet("codex-remote-client", flag.ContinueOnError)
	fs.SetOutput(stderr)
	var inv Invocation
	fs.StringVar(&inv.Options.Host, "host", "", "Tailnet DNS name or IP of the Codex Remote Host")
	fs.StringVar(&inv.Options.StateDir, "state-dir", "", "persistent tsnet state directory")
	fs.StringVar(&inv.Options.AuthKeyEnv, "auth-key-env", defaultAuthKeyEnv, "environment variable containing an optional Tailscale auth key")
	fs.StringVar(&inv.Options.DirectURL, "direct-url", "", "development only: ws:// loopback URL")
	fs.DurationVar(&inv.Options.Deadline, "deadline", 30*time.Second, "RPC deadline")
	fs.StringVar(&inv.Options.ClientID, "client-id", "", "stable client identifier (persisted automatically when omitted)")
	fs.StringVar(&inv.Options.RPCRequestID, "rpc-request-id", "", "explicit Frame request ID for a deliberate RPC retry")
	fs.BoolVar(&inv.Options.JSON, "json", false, "emit machine-readable JSON/NDJSON")
	fs.Usage = func() { usage(stderr) }
	if err := fs.Parse(args); err != nil {
		return Invocation{}, err
	}
	remaining := fs.Args()
	if len(remaining) == 0 {
		inv.Command = "shell"
	} else {
		inv.Command = strings.ToLower(remaining[0])
		inv.Args = remaining[1:]
	}
	if inv.Command == "help" {
		return inv, nil
	}
	if inv.Options.Deadline <= 0 {
		return Invocation{}, errors.New("--deadline must be positive")
	}
	if inv.Options.DirectURL == "" && inv.Options.Host == "" {
		return Invocation{}, errors.New("--host is required unless explicit --direct-url is used")
	}
	if inv.Options.DirectURL != "" && inv.Options.Host != "" {
		return Invocation{}, errors.New("--host and --direct-url are mutually exclusive")
	}
	return inv, nil
}

func usage(w io.Writer) {
	fmt.Fprintln(w, `Usage: codex-remote-client [global flags] <command> [command flags]

Global flags must precede the command. With no command, the interactive shell starts.

Commands:
  get-host                 Show Host/runtime/capability status
  list-directories         List child directories
  list-session-candidates  Discover resumable native Codex sessions
  list-codexes             List managed Codex sessions
  create-codex             Create a managed Codex
  import-session           Import an existing native Codex session
  watch                    Watch one Codex until interrupted
  unwatch                  Stop watching one Codex
  list-history             Read canonical turn history
  start-turn               Start a turn
  interrupt-turn           Interrupt the active turn
  respond-approval         Resolve a pending approval
  respond-user-input       Resolve one or more input questions
  unmanage-codex           Release a Codex management lease
  rename-codex             Change a Codex display title
  forget-codex             Delete an unmanaged Codex Host record
  get-workspace            Show one Codex workspace root and mutation gate
  list-workspace-entries   List a workspace directory
  read-workspace-text-file Read one UTF-8 workspace file
  write-workspace-text-file Write one UTF-8 workspace file
  upload-workspace-entry   Upload a regular file or ZIP directory
  download-workspace-entry Download a regular file or ZIP directory
  shell                    Start the human shell (use global --json for NDJSON)
  help                     Show this help

Production uses embedded tsnet. --direct-url accepts loopback ws:// URLs only and
is an explicit development/test seam.`)
}

// PrintUsage writes the complete top-level help without starting a connection.
func PrintUsage(w io.Writer) { usage(w) }
