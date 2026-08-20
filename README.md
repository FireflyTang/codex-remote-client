# Codex Remote Client

A Linux reference client for controlling native Codex sessions through a
Codex Remote Host.

This functionality-first client provides a human-friendly interactive shell
and one-shot commands for all Codex Remote v1 Host RPCs.

## Connection model

The client embeds a Tailscale `tsnet` node and connects to the Host's plain
WebSocket endpoint inside the user's tailnet. It does not require a system
`tailscaled` process.

On first use, the client prints a Tailscale login URL. Its node identity is
persisted under `$XDG_STATE_HOME/codex-remote-client` or
`~/.local/state/codex-remote-client`. An optional auth key can be supplied via
`TS_AUTHKEY`.

## Quick start

Build the binary:

```bash
make build
```

Start the interactive shell using the Host's MagicDNS name or Tailscale IP:

```bash
./.tools/bin/codex-remote-client --host my-codex-host.example.ts.net shell
```

Create and operate a Codex:

```text
codex> doctor
codex> dirs /home/me/sources
codex> create /home/me/sources/my-project My Project
codex[<codex-id>]> ask inspect this repository and summarize it
codex[<codex-id>]> history
codex[<codex-id>]> interrupt
```

`create`, `import`, and `use` select the Codex and begin watching it. Live
events, approval requests, and structured user-input requests are shown in the
shell. Run `help` there for the complete command list.

Common commands include:

```text
doctor                       Show Host and runtime status
dirs [parent]                List directories
sessions DIR                 Discover native Codex sessions
codexes                      List managed Codexes
create DIR [title]           Create and select a Codex
import SESSION_ID [source]   Import and select an existing session
use CODEX_ID                 Select a Codex
ask TEXT                     Start a turn and stream events
history [CODEX_ID]           Show turn history
interrupt [TURN_ID]          Interrupt a turn
reconnect                    Reconnect and restore watches
```

For scripting and protocol debugging, use the one-shot commands shown by
`--help`, or pass the global `--json` flag for ProtoJSON/NDJSON output. See
[the CLI guide](docs/cli_usage.md) for the full command and retry contract.

## Development

```bash
make check
make build
```

`make check` lints and compiles the Protobuf schema, regenerates Go bindings,
and runs the Go test suite. A loopback-only `--direct-url` mode exists for
local development and black-box tests; normal use goes through embedded
`tsnet`.

## Current scope

This is currently a Linux reference client. Unit and independent fake-Host
tests are included, but validation against a real Codex Remote Host over a real
tailnet is still a follow-up integration step. The browser client with embedded
Tailscale/WASM is planned separately and is not implemented here yet.
