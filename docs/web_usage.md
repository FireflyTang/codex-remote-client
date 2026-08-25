# Web demo usage

The Web demo is the graphical Codex Remote client. It is intended for Chrome
desktop and controls one Host through the browser's embedded Tailscale node.
One Host connection can carry watches for multiple Codex sessions.

## Start the UI

From the repository root:

```bash
make web-dev
```

This installs the pinned Web dependencies, compiles the Go/WASM Tailnet bridge,
and starts Vite on port `4173`, listening on all interfaces (`0.0.0.0`). The
terminal prints the detected machine addresses. Open one of:

- `http://127.0.0.1:4173` from the same machine;
- `http://<LAN-IP>:4173` from another device on the LAN;
- `http://<Tailscale-IP>:4173` from another device in the Tailnet.

The UI development server uses plain HTTP. This demo deliberately does not add
HTTPS or application authentication; the embedded Tailnet still carries the
separate browser-to-Host connection after the page loads.

To produce a static build or run the deterministic Web checks:

```bash
make web-build
make web-check
```

The production files are written to `web/dist`. `web-check` runs the Web unit
tests and production build, including compilation of the real WASM bridge.

## Connect through Tailnet

1. Open the development-machine URL in Chrome desktop: the local, LAN, or
   Tailscale URL printed by `make web-dev`.
2. Enter the Host WebSocket address, for example
   `ws://devbox.example.ts.net/connect`. A Tailscale IP and an optional port
   also work; an omitted port defaults to `80`, and an omitted path defaults to
   `/connect`.
3. Click **连接 Host**.
4. On first use, wait until the page shows **打开 Tailscale 登录**, then click
   that button. Complete the Tailscale login or device approval in the new tab
   and return to the Web client. The client does not navigate to the login page
   automatically.
5. When the Tailnet and Host are ready, the Codex workbench opens.

The Host address, selected Codex, unsent drafts, and browser Tailnet state are
kept in browser storage for the next visit.

## Use the workbench

The left rail lists all Codex sessions returned by the Host. Sessions can be
idle, running, waiting for approval, waiting for an answer, or unavailable.
Select a row to load its history and live view. Active sessions continue to be
watched over the same Host connection.

The left rail has one project entry point: **＋ 打开项目**.

1. Enter the Host-side **项目目录**, or click **浏览**. The directory browser
   supports continuous navigation through child directories, **↑ 上级** and
   path breadcrumbs. Use **选择当前目录** to keep the directory currently
   shown, then click **继续**.
2. The client asks the Host for native Codex Sessions associated with that
   directory and presents all available actions in one list:
   - choose **新建空白 Codex**, optionally provide a title, then click
     **新建并打开**;
   - choose a candidate marked **导入历史**, then click **导入并打开**;
   - choose a candidate marked **打开已有** when the Session is already
     managed, then click **打开 Codex**.
3. Use **返回修改目录** if the selected directory is not the intended project.

If a typed directory does not exist, the client shows **创建这个目录？** before
performing any action. **创建目录并打开** creates it on the Host and starts a
blank Codex there; **取消** returns to the directory step.

The right panel has two tabs:

- **任务上下文** shows the selected Codex directory and state, pending request
  count, file changes reported by the current turn, warnings, and identifiers.
- **项目文件** is available when the Host advertises workspace capability. It
  browses entries, opens bounded text files for editing, uploads a regular file
  or ZIP, and downloads entries. The Host supplies the inline text/upload/
  download and ZIP limits; saves and uploads remain gated until active agents
  stop. It is not a separate client-side sandbox.

To run work, type a task in the composer and click **发送** or press
`Ctrl+Enter` (`Command+Enter` on macOS). The timeline renders agent messages,
reasoning summaries, plans, commands, tools, and file-change diffs as
structured cards. Only one turn can run in a Codex at a time; use **停止** on
the active turn to interrupt it.

Approval cards show only the decisions allowed by the Host. User-input cards
support single choice, multiple choice, and free-form answers. Submit them in
the workbench; no shell commands or request IDs are needed.

## Disconnect and recover

Codex execution belongs to the Host, not the browser. Closing, freezing, or
discarding the tab can break its Tailnet and WebSocket connection, but it does
not stop a turn already running on the Host.

While the page remains runnable, the controller retries a transient
connection, restores watches, and either resumes after the last event or
accepts a full reset from the Host. Per-session unsent drafts remain in browser
storage. After a closed or discarded tab, reopen the page and connect again to
load the Host's current session state and history.

This demo does not provide reliable background execution inside the browser,
service-worker notifications, or hot recovery of the WASM runtime itself.

## Explicit loopback development mode

Local UI and fake-Host development can bypass the WASM Tailnet transport only
with an explicit query parameter:

```text
http://127.0.0.1:4173/?direct=ws://127.0.0.1:8765/connect
```

The `direct` target must be a plain `ws://` loopback address. This mode is not
an automatic fallback and must not be used to reach a remote Host.

The independent browser black-box suite uses this seam with its own fake Host:

```bash
./scripts/web-blackbox.sh
```

It verifies the graphical workflows and protocol payloads without coupling to
the real Host implementation or requiring a Tailnet login.

## Current demo limits

- Chrome desktop is the supported browser target.
- The WebAssembly Tailnet peer is expected to use DERP rather than direct
  peer-to-peer connectivity.
- A backgrounded browser tab may be frozen or discarded; reconnect and restore
  happen only after browser code can run again.
- A real Tailnet login plus real Codex Remote Host has not yet been exercised
  as a joint integration test.
- V1.1.2 provides display-title rename, deletion of sleeping Host records, and
  bounded project workspace list/read/write/upload/download operations. The
  **项目文件** tab is shown only when the Host advertises that capability.
