package cli

import (
	"errors"
	"flag"
	"fmt"
	"io"

	"github.com/FireflyTang/codex-remote-client/internal/transport"
	remotev1 "github.com/FireflyTang/codex-remote-protocol/gen/go/codex/remote/v1"
)

// PreparedInvocation contains everything that can be validated without
// touching client state, tsnet, or the Host network.
type PreparedInvocation struct {
	Invocation Invocation
	Request    *remotev1.Request
	ShellJSON  bool
	OutputFile string
}

func Prepare(inv Invocation, output io.Writer) (PreparedInvocation, error) {
	prepared := PreparedInvocation{Invocation: inv}
	if inv.Command == "help" {
		return prepared, nil
	}
	if inv.Options.DirectURL != "" {
		if _, err := transport.NormalizeEndpoint(inv.Options.DirectURL, true); err != nil {
			return PreparedInvocation{}, fmt.Errorf("--direct-url: %w", err)
		}
	} else if _, err := transport.NormalizeEndpoint(inv.Options.Host, false); err != nil {
		return PreparedInvocation{}, fmt.Errorf("--host: %w", err)
	}
	if inv.Command == "shell" {
		if inv.Options.RPCRequestID != "" {
			return PreparedInvocation{}, errors.New("--rpc-request-id applies to one-shot RPC commands, not shell")
		}
		jsonMode := inv.Options.JSON
		for _, arg := range inv.Args {
			switch arg {
			case "--json":
				jsonMode = true
			case "--help", "-h":
				shellHelp(output)
				return PreparedInvocation{}, flag.ErrHelp
			default:
				return PreparedInvocation{}, fmt.Errorf("shell: unknown argument %q", arg)
			}
		}
		prepared.ShellJSON = jsonMode
		return prepared, nil
	}
	command := inv.Command
	if command == "doctor" {
		command = "get-host"
	}
	request, err := BuildRequest(command, inv.Args, output)
	if err != nil {
		return PreparedInvocation{}, err
	}
	request.RequestId = inv.Options.RPCRequestID
	prepared.Request = request
	if command == "download-workspace-entry" {
		prepared.OutputFile = flagValue(inv.Args, "--output-file")
	}
	return prepared, nil
}
