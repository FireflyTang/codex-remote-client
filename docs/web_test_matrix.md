# Web client test matrix

The Web checks are intentionally independent from the Linux client and the
real Host. `testdata/web_fake_host` is a separate process which implements the
public WebSocket + ProtoJSON contract with hand-authored fixtures. It imports
neither `web/src` nor client `internal` packages. The browser suite serves the
actual Vite production build and controls headless Chromium with Playwright.

Run the complete gate from the repository root:

```bash
./scripts/web-blackbox.sh
```

The suite uses the explicit loopback development seam. A real Tailnet login is
outside this gate; the WASM bridge must have its own compile/adapter tests.

| Area | Black-box evidence |
| --- | --- |
| Connection | Real browser WebSocket, mandatory exact `codex-remote.v1.protojson`, ClientHello/ServerHello 1.1.2 (the fixture rejects non-1.1.2), Host identity, and foreground-aware Ping/Pong |
| Sessions | `ListCodexes`, two simultaneous Codex states, selection, independent history, exactly one Watch per Codex per physical connection |
| Open project entry | The left rail exposes one `打开项目` entry and no separate create/import actions |
| Directory browsing | Starting from a typed parent, clicking a child immediately loads the next level; two-level descent and parent navigation are verified against exact `ListDirectories.parentPath` payloads |
| Existing directory | Empty discovery can create with `createDirectoryIfMissing=false`; ordinary candidates import; already-managed candidates select the existing Codex without create/import; every choice still offers a new blank Codex |
| Missing directory | Only `ERROR_CODE_DIRECTORY_NOT_FOUND` opens a full-path confirmation; cancel sends no create and confirm sends exactly one create with `createDirectoryIfMissing=true`. Other directory errors remain ordinary visible errors. |
| Watch | Initial `RESET`, same-run reconnect `RESUMED` with actual persisted offline-event replay, Host restart `RESET` |
| Turns | Composer `StartTurn`, live structured events and `InterruptTurn` |
| Terminal/history handoff | A running turn streams a bash command/output plus a tool card, then switches out of working state on terminal `TurnUpdated`. Delayed History intentionally returns the same turn with only a final agent item: live command/tool/output and the new final agent must merge into one turn and survive a second equally thin refresh. Failed or temporarily missing History retains the live terminal snapshot. |
| New-thread lifecycle | A newly created app-server thread may reject `ListHistory` as not materialized; the benign pre-first-message error is hidden, first send remains enabled, and terminal refresh shows the materialized first turn. Unrelated history errors remain visible. |
| Items | User, agent, reasoning, plan, command, tool and file-change renderers |
| Events | Codex/turn updates, item start/delta/update/complete, pending request, warning, and monotonic `WorkspaceAccessStateUpdated` |
| Management lease | Managed, expiring-soon warning, unmanaged, busy rejection, explicit unmanage, and StartTurn restoration are rendered and send exact v1.1.2 RPC/Pong payloads |
| Codex lifecycle | Rename updates the displayed title and `CodexUpdated`; archive then forget requires an explicit confirmation, emits terminal `CodexForgotten`, closes only that Watch, and reconciles the rail with `ListCodexes` |
| Workspace | Tree browse (including canonical ProtoJSON root list responses with omitted `relativeDirectory`, while non-root retains it), text read/write with revision and quiescence token, read while busy, disabled writes while running, generation stale protection, and token-gated base64 upload/download with ZIP directory replacement are exercised against the Fake Host limits/errors |
| Approval | Only server-allowed decisions are shown; exact chosen IDL enum and visible RPC failure/retry state are verified |
| User input | Single choice, multiple choice and free-form text in one response; RPC failure remains visible and actionable |
| Recovery | Draft survives a transient disconnect; malformed Host frame reconnects |
| Errors | RPC error remains scoped to its dialog and workspace stays connected |
| Completeness | CurrentView, HistoryPage, Turn, Item and live-event truncation/incomplete reasons are visible |
| Browser errors | Every successful scenario fails on unexpected console errors, page errors or unhandled rejections |
| Warning noise | Repeated `mcpServer/startupStatus/updated` and `thread/goal/cleared` unmapped warnings, including raw JSON, are hidden. Other unmapped events and formal warnings remain visible once. |
| Right panel | `项目文件` and `任务上下文` tabs remain switchable. Files uses only Host-backed workspace tree/read/write/upload/download data, including visible mutation gate and revision state; context retains completeness, modifications and filtered warnings. |
| Responsive shell | At 1440px, side toggles sit at their panel edges near the vertical midpoint; collapsed panels approach zero width, remain recoverable, and persist over reload. At 760px a 72px mobile rail opens mutually exclusive Session/Context drawers with a dismissible backdrop. |
| Process presentation | Five consecutive completed command/tool steps compact to first/last plus an explicit three-step expander; running and failed steps never compact. Completed details start closed while running/failed details start open. File paths remain visible with diff behind a second disclosure, and the final Markdown answer remains after the process card. |
| Running composer | While a turn runs, the Composer primary action becomes Stop and sends `InterruptTurn`; after the terminal event it returns to an enabled Send action. |

The Fake Host remains independent of client implementation. Its fixture tests
validate representative frames with the generated Go types from the pinned
external protocol module, while the browser validator uses the committed Web
schema derived from that release's descriptor. `make protocol-check` proves
that the module, release metadata, descriptor hash, lock, and generated Web
schema agree; see [Protocol dependency](protocol_dependency.md).

The Fake Host exposes loopback-only `/admin` controls and request observations
for deterministic fault injection. Tests assert both the rendered behavior and
the corresponding public request payload; they do not inspect application
state or call reducer/controller functions.
