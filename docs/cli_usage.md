# Linux reference CLI

`codex-remote-client` is the first reference client for exercising every Codex
Remote Host v1 operation. Its normal connection is an application-private,
embedded `tsnet` node; it neither discovers nor requires system `tailscaled`.

## Connect

Build and start the interactive shell:

```bash
make build
./.tools/bin/codex-remote-client --host my-codex-host.tailnet-name.ts.net shell
```

The first run prints the Tailscale authentication URL clearly on stderr. Open
it in a browser and approve the new node. The default persistent state is
`$XDG_STATE_HOME/codex-remote-client`, or
`~/.local/state/codex-remote-client`; reuse it to retain the Tailnet identity.
An auth key is optional and is read from `TS_AUTHKEY` by default. Select a
different environment variable with `--auth-key-env NAME`.

Useful global flags (they precede the command):

```text
--host NAME[:80]       Tailnet DNS name or Tailscale IP of the Host
--state-dir DIR        persistent client identity and embedded-tsnet state
--auth-key-env NAME    optional auth-key environment variable
--deadline 30s         per-RPC deadline
--client-id ID         override the automatically persisted client ID
--rpc-request-id ID    reuse an exact Frame request ID for a one-shot RPC retry
--json                 stable ProtoJSON/NDJSON output
```

`--direct-url ws://127.0.0.1:PORT/connect` is deliberately restricted to
loopback. It is a test/development seam, is never selected automatically, and
does not represent the production connection model. It is mutually exclusive
with `--host`; supplying both is rejected before any client state or network is
touched.

## A real shell flow

The default shell is designed for a person rather than a test harness:

```text
$ ./.tools/bin/codex-remote-client --host devbox.example.ts.net shell
Starting embedded Tailscale node "codex-client-..."...
Tailnet ready ([100.x.y.z])
Connected: Host ..., runtime RUNTIME_STATUS_READY, protocol 1.1.2
Codex Remote interactive shell. Type help for commands; quit exits.

codex> doctor
Host devbox (...): ready
Runtime: ready  Codex 0.147.0  restarts 0

codex> dirs /home/me/sources
project-a    /home/me/sources/project-a

codex> create /home/me/sources/project-a Project A
Created abc123 (/home/me/sources/project-a), directory-created=false deduplicated=false
Watching abc123: reset at event 0 (current: idle)

codex[abc123]> ask inspect this repository and summarize it
Turn started: turn-1 (deduplicated=false)
[abc123 #4] agent: I found ...

codex[abc123]> history
turn-1    completed    3 items
```

`create`, `import`, and `use` select and watch the Codex automatically. `ask`
also ensures the watch exists before starting the turn, so live activity is not
silently lost. Connection loss/reconnect status is printed explicitly;
`reconnect` creates a fresh connection and restores successful watches with
their paired Host-run/event cursor.

Pending approval events print the Codex ID and only the decisions allowed by
that request. The preferred commands carry the Codex ID explicitly, which
prevents answering a request from a different concurrently watched Codex:

```text
approve CODEX_ID APPROVAL_ID allow
approve CODEX_ID APPROVAL_ID allow-for-session
approve CODEX_ID APPROVAL_ID deny
```

Pending structured input prints its question and stable option IDs. Select
one or more options with commas, and distinguish free-form text with `:=`:

```text
answer CODEX_ID REQUEST_ID QUESTION_ID=OPTION_A,OPTION_B
answer CODEX_ID REQUEST_ID QUESTION_ID:=custom-text
```

The shell validates question IDs, option IDs, multi-select, and free-form
capabilities and pending ownership against that Codex's watched `CurrentView`.
Resolved requests are displayed as state but never printed as actionable
prompts. The shorter forms without `CODEX_ID` remain available when a current
Codex was selected with `use`. For whitespace-rich or scripted
answers, use the typed command with `--answers-json`.

## Typed commands

All twenty-two Host RPCs have a typed command:

```bash
./.tools/bin/codex-remote-client --host HOST get-host
./.tools/bin/codex-remote-client --host HOST list-directories --parent /home/me --page-size 50
./.tools/bin/codex-remote-client --host HOST list-session-candidates --cwd /home/me/project
./.tools/bin/codex-remote-client --host HOST list-codexes
./.tools/bin/codex-remote-client --host HOST create-codex --cwd /home/me/project --title demo
./.tools/bin/codex-remote-client --host HOST import-session --session-id SESSION --source codex
./.tools/bin/codex-remote-client --host HOST watch --codex-id CODEX
./.tools/bin/codex-remote-client --host HOST unwatch --codex-id CODEX
./.tools/bin/codex-remote-client --host HOST list-history --codex-id CODEX
./.tools/bin/codex-remote-client --host HOST start-turn --codex-id CODEX --text 'hello'
./.tools/bin/codex-remote-client --host HOST interrupt-turn --codex-id CODEX --turn-id TURN
./.tools/bin/codex-remote-client --host HOST respond-approval --codex-id CODEX --approval-id ID --decision allow
./.tools/bin/codex-remote-client --host HOST respond-user-input --codex-id CODEX --request-id ID --select Q=OPT --free-form Q2=text
./.tools/bin/codex-remote-client --host HOST unmanage-codex --codex-id CODEX
./.tools/bin/codex-remote-client --host HOST rename-codex --codex-id CODEX --title 'New title'
./.tools/bin/codex-remote-client --host HOST forget-codex --codex-id CODEX
./.tools/bin/codex-remote-client --host HOST get-workspace --codex-id CODEX
./.tools/bin/codex-remote-client --host HOST list-workspace-entries --codex-id CODEX --directory src
./.tools/bin/codex-remote-client --host HOST read-workspace-text-file --codex-id CODEX --path README.md
./.tools/bin/codex-remote-client --host HOST write-workspace-text-file --codex-id CODEX --path README.md --content-file ./README.md --condition replace-only --expected-revision REVISION --expected-quiescence-token TOKEN
./.tools/bin/codex-remote-client --host HOST upload-workspace-entry --codex-id CODEX --destination assets --kind zip --content-file ./assets.zip --expected-quiescence-token TOKEN
./.tools/bin/codex-remote-client --host HOST download-workspace-entry --codex-id CODEX --path assets --output-file ./assets.zip
```

`respond-user-input --answers-json FILE` accepts a ProtoJSON array of
`UserInputAnswer` objects. `--select question_id=option_id` and
`--free-form question_id=text` are repeatable. `start-turn --text` is also
repeatable and supports `--model`, `--mode`, `--approval-policy`, and
`--reasoning-effort`.

`unmanage-codex` only archives the Host management lease; it does not delete
the Host record or workspace. `forget-codex` permanently removes an unmanaged
Host record while leaving the native session untouched.

Use `get-workspace` before a mutation and copy its quiescence token. Every
text write or upload requires `--expected-quiescence-token`; text
`create-only` requires an empty revision, `replace-only` requires
`--expected-revision`, and `upsert` accepts either the empty expected-absent
revision or a current revision. Upload is always create-or-complete-replace and
does not accept a revision or write condition.

Without `--json`, typed commands print a compact human summary. With `--json`,
a one-shot command writes exactly one `Response` ProtoJSON object to stdout.
Remote errors and local failures go to stderr and produce a non-zero exit.
Once an RPC has been constructed, every RPC failure includes its actual
`request_id`. If a side-effecting request has an unknown outcome after a broken
connection, inspect state first and retry deliberately with the same ID:

```bash
./.tools/bin/codex-remote-client --host HOST --rpc-request-id original-id \
  start-turn --codex-id CODEX --text 'same input'
```

Global flags, including `--rpc-request-id`, must precede the command. The
`respond-user-input` command's later `--request-id` identifies the pending
user-input request and is intentionally distinct. Reusing a Frame request ID
with changed payload is a conflict by design; the retry must be byte-for-byte
equivalent at the protocol request-body level.

`watch` writes NDJSON envelopes: first `{"kind":"response","response":...}`,
then `{"kind":"event","event":...}`.

An initial Watch omits both cursor fields. A resumed Watch always sends the
paired `afterEventSeq` and `afterHostRunId`; event sequence zero is retained as
an explicitly present cursor. Explicit CLI cursor flags must likewise be
provided together. Reconnect uses the client's accepted CurrentView/event head
and the Host run ID, allowing the Host to choose replay or a restart RESET.

## NDJSON shell

For automation and protocol diagnosis, start `--json shell`. Each stdin line is:

```json
{"op":"rpc","requestId":"r1","type":"getHost","payload":{}}
{"op":"state","codexId":"abc123"}
{"op":"reconnect"}
{"op":"close"}
```

RPC types are the lower-camel protocol names: `getHost`, `listDirectories`,
`listSessionCandidates`, `listCodexes`, `createCodex`, `importSession`,
`watchCodex`, `unwatchCodex`, `listHistory`, `startTurn`, `interruptTurn`,
`respondApproval`, `respondUserInput`, `unmanageCodex`, `renameCodex`,
`forgetCodex`, `getWorkspace`,
`listWorkspaceEntries`, `readWorkspaceTextFile`, `writeWorkspaceTextFile`,
`uploadWorkspaceEntry`, and `downloadWorkspaceEntry`. RPC lines execute
concurrently. Payloads are strict ProtoJSON, so workspace bytes use base64 and
workspace enums use their named protocol values.
Stdout is NDJSON with `kind` equal to `connection`, `response`, `event`,
`state`, or `error`; stderr remains diagnostic-only.
Connection transition objects come only from the client's real connection
change stream; `reconnect` does not synthesize a duplicate `connected` object.
`close` and stdin EOF cancel in-flight shell RPCs before waiting for workers, so
shutdown does not wait for their full RPC deadlines.

Both shell modes also stop promptly on `SIGINT`/`SIGTERM` even when stdin is an
open pipe with no data. Go cannot cancel an arbitrary blocked `io.Reader`, so a
reader goroutine may remain blocked briefly inside the exiting process; client,
WebSocket, and embedded-tsnet shutdown never wait for that goroutine.
