function isLoopback(hostname) {
  return hostname === "localhost" || hostname === "127.0.0.1" || hostname === "[::1]" || hostname === "::1";
}

export const CODEX_REMOTE_SUBPROTOCOL = "codex-remote.v1.protojson";

// This is deliberately separate from the future Tailnet/WASM adapter. It is a
// visible development seam and refuses accidental LAN/public WebSocket URLs.
export function createLoopbackWebSocketAdapter(WebSocketImpl = globalThis.WebSocket) {
  if (!WebSocketImpl) throw new Error("WebSocket is unavailable in this browser");
  return (url) => {
    const parsed = new URL(url, globalThis.location?.href);
    if (parsed.protocol !== "ws:" || !isLoopback(parsed.hostname)) {
      throw new Error("The development WebSocket adapter only permits ws:// loopback addresses");
    }
    return new WebSocketImpl(parsed.href, CODEX_REMOTE_SUBPROTOCOL);
  };
}

export function createBrowserWebSocketAdapter(WebSocketImpl = globalThis.WebSocket) {
  if (!WebSocketImpl) throw new Error("WebSocket is unavailable in this browser");
  return (url) => new WebSocketImpl(url);
}
