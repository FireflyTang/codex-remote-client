import React from "react";
import { createRoot } from "react-dom/client";
import App from "./App.jsx";
import { createCodexRemoteController } from "./lib/controller.js";
import { createLoopbackWebSocketAdapter } from "./lib/loopback-socket.js";
import { createTailnetClient } from "../wasm/tailnet-socket.js";

async function boot() {
  const params = new URLSearchParams(globalThis.location.search);
  const directURL = params.get("direct");
  let socketFactory;
  let tailnet = null;
  if (directURL) {
    const parsed = new URL(directURL);
    if (parsed.protocol !== "ws:") throw new Error("?direct requires a ws:// loopback URL");
    globalThis.localStorage.setItem("codexRemote.url", parsed.href);
    socketFactory = createLoopbackWebSocketAdapter();
  } else {
    tailnet = await createTailnetClient();
    socketFactory = tailnet.socketFactory;
  }
  const controller = createCodexRemoteController({ socketFactory, tailnet });
  createRoot(document.getElementById("root")).render(
    <React.StrictMode><App controller={controller} /></React.StrictMode>,
  );
}

boot().catch((error) => {
  createRoot(document.getElementById("root")).render(
    <main style={{ maxWidth: 720, margin: "12vh auto", padding: 24, fontFamily: "system-ui" }}>
      <h1>Codex Remote 无法启动</h1><p>{error.message || String(error)}</p>
      <p>请先运行 <code>make web-wasm</code>，或使用 <code>?direct=ws://127.0.0.1:PORT/connect</code> 调试。</p>
    </main>,
  );
});
