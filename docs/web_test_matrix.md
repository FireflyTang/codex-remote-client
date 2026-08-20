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
| Connection | Real browser WebSocket, mandatory exact `codex-remote.v1.protojson`, ClientHello/ServerHello 1.0, Host identity, Ping/Pong |
| Sessions | `ListCodexes`, two simultaneous Codex states, selection, independent history, exactly one Watch per Codex per physical connection |
| Creation | Directory browsing, chosen path, title and create-missing flag |
| Import | Candidate discovery, selection and imported Codex opening |
| Watch | Initial `RESET`, same-run reconnect `RESUMED` with actual persisted offline-event replay, Host restart `RESET` |
| Turns | Composer `StartTurn`, live structured events and `InterruptTurn` |
| Items | User, agent, reasoning, plan, command, tool and file-change renderers |
| Events | Codex/turn updates, item start/delta/update/complete, pending request and warning |
| Approval | Only server-allowed decisions are shown; exact chosen IDL enum and visible RPC failure/retry state are verified |
| User input | Single choice, multiple choice and free-form text in one response; RPC failure remains visible and actionable |
| Recovery | Draft survives a transient disconnect; malformed Host frame reconnects |
| Errors | RPC error remains scoped to its dialog and workspace stays connected |
| Completeness | CurrentView, HistoryPage, Turn, Item and live-event truncation/incomplete reasons are visible |
| Browser errors | Every successful scenario fails on unexpected console errors, page errors or unhandled rejections |

The Fake Host validates its representative frames with the generated public
IDL in fixture tests, while remaining independent of client implementation.
It exposes loopback-only `/admin` controls and request observations
for deterministic fault injection. Tests assert both the rendered behavior and
the corresponding public request payload; they do not inspect application
state or call reducer/controller functions.
