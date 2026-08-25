import { describe, expect, it, vi } from "vitest";
import { HostTransport } from "./transport.js";

class FakeSocket {
  constructor() { this.readyState = 0; this.listeners = {}; this.sent = []; }
  addEventListener(name, listener) { (this.listeners[name] ||= new Set()).add(listener); }
  removeEventListener(name, listener) { this.listeners[name]?.delete(listener); }
  emit(name, value = {}) { for (const listener of this.listeners[name] || []) listener(value); }
  send(raw) { this.sent.push(JSON.parse(raw)); }
  close() { this.readyState = 3; }
}

const hello = { serverHello: {
  connectionId: "conn", hostId: "host", hostRunId: "run",
  protocolVersion: { major: 1, minor: 1, patch: 2 }, hostVersion: "demo", hostStatus: "HOST_STATUS_READY",
  runtime: { status: "RUNTIME_STATUS_READY" }, capabilities: {}, heartbeatIntervalMs: "1000",
  connectionTimeoutMs: "3000", maxFrameBytes: "100000",
} };

async function connected(options = {}) {
  const socket = new FakeSocket();
  const transport = new HostTransport({ socketFactory: () => socket, clientId: "client", clientRunId: "client-run", ...options });
  const promise = transport.connect("ws://127.0.0.1/connect");
  socket.readyState = 1; socket.emit("open");
  while (!socket.sent.length) await Promise.resolve();
  expect(socket.sent[0].clientHello.protocolVersion).toEqual({ major: 1, minor: 1, patch: 2 });
  socket.emit("message", { data: JSON.stringify(hello) });
  await promise;
  return { socket, transport };
}

describe("HostTransport", () => {
  it("rejects an adapter socket that is already closed", async () => {
    const socket = new FakeSocket(); socket.readyState = 3;
    const transport = new HostTransport({ socketFactory: () => socket, clientId: "client", clientRunId: "run" });
    await expect(transport.connect("ws://127.0.0.1/connect")).rejects.toThrow(/closed before opening/);
    expect([...Object.values(socket.listeners)].every((set) => set.size === 0)).toBe(true);
  });

  it("rejects and cleans up when a connecting socket closes", async () => {
    const socket = new FakeSocket();
    const transport = new HostTransport({ socketFactory: () => socket, clientId: "client", clientRunId: "run", openTimeoutMs: 1000 });
    const connecting = transport.connect("ws://127.0.0.1/connect");
    await Promise.resolve();
    socket.emit("close");
    await expect(connecting).rejects.toThrow(/closed before opening/);
    expect([...Object.values(socket.listeners)].every((set) => set.size === 0)).toBe(true);
  });

  it("times out and cleans up when Host never sends ServerHello", async () => {
    vi.useFakeTimers();
    const socket = new FakeSocket(); socket.readyState = 1;
    const transport = new HostTransport({ socketFactory: () => socket, clientId: "client", clientRunId: "run", helloTimeoutMs: 50 });
    const connecting = transport.connect("ws://127.0.0.1/connect");
    const rejected = expect(connecting).rejects.toThrow(/ServerHello timed out/);
    while (!socket.sent.length) await Promise.resolve();
    await vi.advanceTimersByTimeAsync(50);
    await rejected;
    expect(socket.listeners.message?.size || 0).toBe(0);
    expect(socket.listeners.close?.size || 0).toBe(0);
    expect(socket.listeners.error?.size || 0).toBe(0);
    vi.useRealTimers();
  });

  it("cannot lose an immediate ServerHello emitted by send", async () => {
    const socket = new FakeSocket();
    socket.readyState = 1;
    socket.send = function send(raw) {
      this.sent.push(JSON.parse(raw));
      this.emit("message", { data: JSON.stringify(hello) });
    };
    const transport = new HostTransport({ socketFactory: () => socket, clientId: "client", clientRunId: "run" });
    await expect(transport.connect("ws://127.0.0.1/connect")).resolves.toMatchObject({ hostId: "host", hostRunId: "run" });
    transport.close();
  });

  it("rejects ServerHello when the required protocol minor is omitted", async () => {
    const socket = new FakeSocket();
    socket.readyState = 1;
    socket.send = function send(raw) {
      this.sent.push(JSON.parse(raw));
      this.emit("message", { data: JSON.stringify({
        serverHello: { ...hello.serverHello, protocolVersion: { major: 1 } },
      }) });
    };
    const transport = new HostTransport({ socketFactory: () => socket, clientId: "client", clientRunId: "run" });
    await expect(transport.connect("ws://127.0.0.1/connect")).rejects.toThrow("Host protocol must be 1.1.2");
  });

  it("rejects ServerHello with a v1.0 protocol minor", async () => {
    const socket = new FakeSocket();
    socket.readyState = 1;
    socket.send = function send(raw) {
      this.sent.push(JSON.parse(raw));
      this.emit("message", { data: JSON.stringify({
        serverHello: { ...hello.serverHello, protocolVersion: { major: 1, minor: 0 } },
      }) });
    };
    const transport = new HostTransport({ socketFactory: () => socket, clientId: "client", clientRunId: "run" });
    await expect(transport.connect("ws://127.0.0.1/connect")).rejects.toThrow("Host protocol must be 1.1.2");
  });

  it("rejects ServerHello when the required protocol patch is omitted", async () => {
    const socket = new FakeSocket();
    socket.readyState = 1;
    socket.send = function send(raw) {
      this.sent.push(JSON.parse(raw));
      this.emit("message", { data: JSON.stringify({ serverHello: { ...hello.serverHello, protocolVersion: { major: 1, minor: 1 } } }) });
    };
    const transport = new HostTransport({ socketFactory: () => socket, clientId: "client", clientRunId: "run" });
    await expect(transport.connect("ws://127.0.0.1/connect")).rejects.toThrow("Host protocol must be 1.1.2");
  });

  it("accepts complete workspace capabilities and rejects a zero limit", async () => {
    const complete = { maxTextFileBytes: "1", maxInlineUploadBytes: "1", maxInlineDownloadBytes: "1", maxArchiveExpandedBytes: "1", maxArchiveEntryCount: 1 };
    const valid = new FakeSocket(); valid.readyState = 1;
    valid.send = function send(raw) { this.sent.push(JSON.parse(raw)); this.emit("message", { data: JSON.stringify({ serverHello: { ...hello.serverHello, capabilities: { workspace: complete } } }) }); };
    await expect(new HostTransport({ socketFactory: () => valid, clientId: "client", clientRunId: "run" }).connect("ws://127.0.0.1/connect")).resolves.toBeTruthy();

    const invalid = new FakeSocket(); invalid.readyState = 1;
    invalid.send = function send(raw) { this.sent.push(JSON.parse(raw)); this.emit("message", { data: JSON.stringify({ serverHello: { ...hello.serverHello, capabilities: { workspace: { ...complete, maxArchiveEntryCount: 0 } } } }) }); };
    await expect(new HostTransport({ socketFactory: () => invalid, clientId: "client", clientRunId: "run" }).connect("ws://127.0.0.1/connect")).rejects.toThrow("workspace capability limits must all be nonzero");
  });

  it("removes the hello listeners when sending ClientHello fails", async () => {
    const socket = new FakeSocket();
    socket.readyState = 1;
    socket.send = () => { throw new Error("send failed"); };
    const transport = new HostTransport({ socketFactory: () => socket, clientId: "client", clientRunId: "run" });
    await expect(transport.connect("ws://127.0.0.1/connect")).rejects.toThrow("send failed");
    expect(socket.listeners.message?.size || 0).toBe(0);
    expect(socket.listeners.close?.size || 0).toBe(0);
  });

  it("handshakes and multiplexes an RPC response", async () => {
    const { socket, transport } = await connected();
    const result = transport.request("getHost", {}, "request-1");
    expect(socket.sent.at(-1).request.getHost).toEqual({});
    socket.emit("message", { data: JSON.stringify({ response: { requestId: "request-1", respondedAtUnixMs: "1", getHost: { host: { hostId: "host" } } } }) });
    await expect(result).resolves.toEqual({ host: { hostId: "host" } });
    transport.close();
  });

  it("answers Host heartbeat ping", async () => {
	const { socket, transport } = await connected();
	transport.setForegroundCodexIds(["codex-b", "codex-a", "codex-a", ""]);
	socket.emit("message", { data: JSON.stringify({ ping: { nonce: "7", sentAtUnixMs: "10" } }) });
	expect(socket.sent.at(-1).pong.nonce).toBe("7");
	expect(socket.sent.at(-1).pong.foregroundCodexIds).toEqual(["codex-a", "codex-b"]);
	transport.close();
  });

  it("consumes one valid late response for a timed-out request and rejects its duplicate", async () => {
    vi.useFakeTimers();
    const onClose = vi.fn();
    const { socket, transport } = await connected({ requestTimeoutMs: 50, onClose });
    const request = transport.request("getHost", {}, "late-1");
    const rejected = expect(request).rejects.toThrow(/timed out/);
    await vi.advanceTimersByTimeAsync(50);
    await rejected;
    const response = JSON.stringify({ response: { requestId: "late-1", respondedAtUnixMs: "60", getHost: { host: { hostId: "host" } } } });
    socket.emit("message", { data: response });
    expect(onClose).not.toHaveBeenCalled();
    socket.emit("message", { data: response });
    expect(onClose).toHaveBeenCalledOnce();
    vi.useRealTimers();
  });
});
