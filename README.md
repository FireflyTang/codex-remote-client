# Codex Remote Client

Functionality-first clients for controlling native Codex sessions through a
Codex Remote Host. The repository contains a Linux reference CLI and a Web
demo with an embedded Tailscale userspace node.

## Web demo

The Web client provides a graphical workspace for normal use: connect to one
Host, open a project, switch between multiple Codex sessions, start and stop
turns, follow structured output, and answer approval or user-input requests.
Opening a project is one guided flow: choose its Host-side directory, then
create a blank Codex, import a discovered native Session, or open the Codex
that already manages that Session. Host turns continue when the browser
disconnects; reconnecting restores watched state when the browser is able to
run again.

Start the development server:

```bash
make web-dev
```

The development server listens on all interfaces. Open it using whichever
address reaches the development machine:

- local browser: `http://127.0.0.1:4173`
- another LAN device: `http://<LAN-IP>:4173`
- another Tailnet device: `http://<Tailscale-IP>:4173`

Then enter the Host endpoint such as
`ws://devbox.example.ts.net/connect`, and click **连接 Host**. On first use,
wait for **打开 Tailscale 登录** to appear, click it, finish login in the new
tab, and return to the workbench. The login page is never opened
automatically.

This is plain HTTP for the functionality-first personal demo. Binding the Vite
development server broadly does not add application authentication or HTTPS;
run it only on networks where you intend other devices to reach it.

Build or check the Web client with:

```bash
make web-build
make web-check
./scripts/web-blackbox.sh
```

`web-check` runs Web unit tests and builds the real Go/WASM artifact. The
black-box script is independent of a real Host: it drives the production Web
build in Chrome through a separate fake WebSocket server. Neither command
performs a real interactive Tailnet login.

See [the Web usage guide](docs/web_usage.md) and
[the Tailnet transport notes](docs/web_transport.md). A loopback-only direct
mode is available for local development; normal use always goes through the
embedded Tailnet transport.

The right panel separates **Project files** from **Task context**. Task context
shows the current directory, state, pending work, turn file changes, warnings,
and identifiers. When the Host advertises workspace capability, Project files
can browse directories, read and edit text files, upload a regular file or ZIP,
and download entries. Reads and downloads remain available while work is active;
edits and uploads require the Host's quiescence gate. These are bounded inline
operations: the Host advertises the text, upload, download, ZIP expansion, and
ZIP-entry limits, and the UI displays the upload/download limits it can enforce.
It does not create a separate client-side sandbox.

## Linux reference client

The Linux client provides a human-friendly interactive shell and one-shot
commands for all Codex Remote v1.1.2 Host RPCs.

## Connection model

The client embeds a Tailscale `tsnet` node and connects to the Host's plain
WebSocket endpoint inside the user's tailnet. It does not require a system
`tailscaled` process. The supported Linux binary connects directly to the
Tailscale control plane and DERP, ignoring `HTTP_PROXY`, `HTTPS_PROXY`, and
`ALL_PROXY` without changing the process environment or system proxy settings.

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
unmanage [CODEX_ID]          Archive a Codex management lease
rename CODEX_ID TITLE        Change a Codex display title
forget [CODEX_ID]            Delete an unmanaged Host record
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

The protocol authority is
[`FireflyTang/codex-remote-protocol`](https://github.com/FireflyTang/codex-remote-protocol).
This client is pinned to its `v1.1.2` release and imports the generated Go
module directly; it does not keep a local `.proto` or generated Go copy.
`make check` verifies the pinned release and its committed, descriptor-derived
Web schema before running the Go test suite. See
[Protocol dependency](docs/protocol_dependency.md) for the exact pin and
upgrade procedure.

A loopback-only `--direct-url` mode exists for local development and black-box
tests; normal use goes through embedded `tsnet`.

## Current scope

Both clients target a personal Linux-hosted demo. Unit tests and independent
fake-Host black-box tests are included. Opt-in real-Host CLI smoke/full
integration is available in this repository; see [real Host CLI integration](docs/integration.md).
Validation of the Web client against a real Codex Remote Host over a real
Tailnet remains a separate integration step.

V1.1.2 provides display-title rename plus deletion of unmanaged Host records,
and bounded workspace list/read/write/upload/download RPCs. Forget leaves the
native session intact. The Web UI surfaces workspace actions only when the Host
advertises workspace capability and its quiescence gate permits mutation.
