import { describe, expect, it, vi } from "vitest";
import { CODEX_REMOTE_SUBPROTOCOL, createLoopbackWebSocketAdapter } from "./loopback-socket.js";

describe("loopback WebSocket adapter", () => {
  it("requests the exact Codex Remote subprotocol", () => {
    const Socket = vi.fn(function Socket(url, subprotocol) { this.url = url; this.subprotocol = subprotocol; });
    const socket = createLoopbackWebSocketAdapter(Socket)("ws://127.0.0.1:8765/connect");
    expect(Socket).toHaveBeenCalledWith("ws://127.0.0.1:8765/connect", CODEX_REMOTE_SUBPROTOCOL);
    expect(socket.subprotocol).toBe("codex-remote.v1.protojson");
  });

  it("continues to reject non-loopback URLs", () => {
    expect(() => createLoopbackWebSocketAdapter(vi.fn())("ws://devbox.local/connect")).toThrow(/loopback/);
  });
});
