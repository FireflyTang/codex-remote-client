# Web Tailnet transport

The Web demo embeds a Tailscale userspace node in Go/WebAssembly. Its design is
a small fork of `tailscale.com/cmd/tsconnect/wasm` at the version pinned in
`go.mod`:

```text
browser UI
  -> Go/WASM Tailscale userspace engine + netstack
  -> tsdial.UserDial("tcp", "host:80")
  -> RFC6455 ws://host/connect
  -> codex-remote.v1.protojson
```

The browser's native `WebSocket` is never used for a Tailnet Host. The native
socket adapter exists only behind an explicit loopback development switch.
The inner WebSocket is plain `ws`; Tailscale already encrypts and authenticates
the path for this personal demo.

Host traffic carried by WASM `UserDial` does not use system proxy variables.
Public control-plane requests and DERP WebSockets are still browser requests
and follow browser/OS proxy policy; JavaScript cannot force them to bypass it.

## Build and run

```bash
make web-build
make web-dev
```

`web-wasm` uses the repository-pinned Go toolchain, copies that toolchain's
`wasm_exec.js`, and builds `web/public/codex-remote-tailnet.wasm`. Both files are
generated and ignored by Git. Loading the page without them produces an
explicit startup error.

The initial page starts the ephemeral Tailnet node. After the user clicks
**连接 Host**, a node in `NeedsLogin` starts interactive login and publishes a
login URL. The page displays **打开 Tailscale 登录**; the user must click that
button to open the URL in a new tab. There is no automatic navigation.
Browser-backed Tailscale state allows returning to the page without starting
from empty state every time. After the Tailnet reaches `Running`, the Host URL
entered in the connection screen is dialed through `UserDial`.

For a local fake Host only, bypass WASM explicitly:

```text
http://127.0.0.1:4173/?direct=ws://127.0.0.1:8765/connect
```

The `direct` value must be a plain loopback `ws://` URL. It is not a fallback:
normal page loads fail visibly if the WASM transport is unavailable.

## JavaScript bridge

The WASM module installs `newCodexRemoteTailnet(config)`. Its object exposes:

- `run(callbacks)` for Tailnet state, login URL, netmap, socket state, message,
  and recoverable panic notifications;
- `login()` and `logout()`;
- `connect(url)`, `send(text)`, and `close()` for one inner Host WebSocket.

`web/wasm/tailnet-socket.js` wraps this object as the WebSocket-like
`socketFactory` expected by `createCodexRemoteController`. The controller still
owns the Codex protocol handshake, RPC multiplexing, Watch replay, and reconnect
policy; the WASM bridge only owns the Tailnet and RFC6455 byte path.

## Demo limitations

- Chrome desktop is the target for this version.
- The browser peer uses DERP; direct peer-to-peer Tailnet connectivity is not
  expected from this WebAssembly transport.
- A backgrounded, frozen, or discarded tab can lose the Tailnet and WebSocket.
  Host turns continue; the controller reconnects and restores Watch state when
  the page can run again.
- One page maintains one inner Host connection. Multiple Codex watches are
  multiplexed over that connection.
- The current protocol has no session rename, session deletion, or arbitrary
  workspace file browsing operations. File changes and diffs already present
  in turn events can still be rendered.
- There is no WSS, certificate management, security hardening, service worker,
  background notification, or hot recovery work in this demo.
- `web-check` compiles the real WASM binary and runs local tests, but deliberately
  does not automate an interactive Tailscale login or require a live Tailnet.
