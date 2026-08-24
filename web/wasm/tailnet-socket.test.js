import { afterEach, describe, expect, it, vi } from "vitest";
import { createTailnetClient } from "./tailnet-socket.js";

describe("Tailnet WebSocket adapter", () => {
  afterEach(() => { delete globalThis.newCodexRemoteTailnet; vi.restoreAllMocks(); });

  it("adapts the WASM callbacks to the controller socketFactory", async () => {
    let callbacks;
    const consoleInfo = vi.spyOn(console, "info").mockImplementation(() => {});
    const ipn = {
      run(value) { callbacks = value; value.notifyState("Running"); },
      login: vi.fn(), logout: vi.fn(), close: vi.fn(),
      async connect() { callbacks.notifySocketState("open", "host:80"); },
      send: vi.fn(async () => {}),
    };
    globalThis.newCodexRemoteTailnet = () => ipn;
    const client = await createTailnetClient({ storage: null });
    const socket = await client.socketFactory("ws://host/connect");
    expect(socket.readyState).toBe(1);
    const messages = [];
    socket.addEventListener("message", (event) => messages.push(event.data));
    callbacks.notifyMessage("hello");
    expect(messages).toEqual(["hello"]);
    callbacks.notifyDiagnostic("Host socket open address=host:80");
    expect(consoleInfo).toHaveBeenCalledWith("[Codex Remote] Host socket open address=host:80");
    socket.send("request");
    expect(ipn.send).toHaveBeenCalledWith("request");
    socket.close();
    expect(ipn.close).toHaveBeenCalled();
    expect(socket.readyState).toBe(3);
  });

  it("starts interactive login when the backend needs it", async () => {
    let callbacks;
    const ipn = {
      run(value) { callbacks = value; value.notifyState("NeedsLogin"); },
      login: vi.fn(), logout: vi.fn(), close: vi.fn(), send: vi.fn(), connect: vi.fn(),
    };
    globalThis.newCodexRemoteTailnet = () => ipn;
    const client = await createTailnetClient({ storage: null });
    const waiting = client.waitUntilRunning(1000);
    expect(ipn.login).toHaveBeenCalledOnce();
    callbacks.notifyState("Running");
    await waiting;
  });

  it("forwards staged diagnostics without changing connection errors", async () => {
    let callbacks;
    const diagnostics = [];
    const ipn = {
      run(value) { callbacks = value; value.notifyState("Running"); },
      login: vi.fn(), logout: vi.fn(), close: vi.fn(), send: vi.fn(),
      connect: vi.fn(async () => { throw new Error("Tailnet TCP dial failed address=host:80 elapsed=20s: timeout"); }),
    };
    globalThis.newCodexRemoteTailnet = () => ipn;
    const client = await createTailnetClient({ storage: null, onDiagnostic: (message) => diagnostics.push(message) });
    callbacks.notifyDiagnostic("connect target resolved url=ws://host/connect address=host:80");
    callbacks.notifyDiagnostic("Tailnet TCP dial start address=host:80");

    await expect(client.socketFactory("ws://host/connect")).rejects.toThrow("Tailnet TCP dial failed");
    expect(diagnostics).toEqual([
      "connect target resolved url=ws://host/connect address=host:80",
      "Tailnet TCP dial start address=host:80",
    ]);
  });
});
