import { decodeFrame, encodeFrame, framePayload, responseResult } from "../protocol/frame.js";

export class RPCError extends Error {
  constructor(detail) {
    super(detail?.message || "Host RPC failed");
    this.name = "RPCError";
    this.detail = detail;
  }
}

function add(socket, event, listener) {
  if (socket.addEventListener) socket.addEventListener(event, listener);
  else socket[`on${event}`] = listener;
}

function remove(socket, event, listener) {
  if (socket.removeEventListener) socket.removeEventListener(event, listener);
  else if (socket[`on${event}`] === listener) socket[`on${event}`] = null;
}

function waitForOpen(socket, timeoutMs) {
  if (socket.readyState === 1) return Promise.resolve();
  if (socket.readyState >= 2) return Promise.reject(new Error("WebSocket closed before opening"));
  return new Promise((resolve, reject) => {
    const opened = () => { cleanup(); resolve(); };
    const failed = () => { cleanup(); reject(new Error("WebSocket connection failed")); };
    const closed = () => { cleanup(); reject(new Error("WebSocket closed before opening")); };
    const timer = setTimeout(() => { cleanup(); reject(new Error("WebSocket open timed out")); }, timeoutMs);
    const cleanup = () => {
      clearTimeout(timer); remove(socket, "open", opened); remove(socket, "error", failed); remove(socket, "close", closed);
    };
    add(socket, "open", opened); add(socket, "error", failed); add(socket, "close", closed);
  });
}

export class HostTransport {
  constructor({ socketFactory, clientId, clientRunId, now = Date.now, requestTimeoutMs = 20_000, openTimeoutMs = 15_000, helloTimeoutMs = 10_000, retiredRequestLimit = 1024, onEvent, onClose }) {
    this.socketFactory = socketFactory;
    this.clientId = clientId;
    this.clientRunId = clientRunId;
    this.now = now;
    this.requestTimeoutMs = requestTimeoutMs;
    this.openTimeoutMs = openTimeoutMs;
    this.helloTimeoutMs = helloTimeoutMs;
    this.retiredRequestLimit = retiredRequestLimit;
    this.onEvent = onEvent;
    this.onClose = onClose;
    this.pending = new Map();
    this.retired = new Map();
    this.socket = null;
    this.hello = null;
    this.closed = false;
    this.foregroundCodexIds = [];
  }

  async connect(url) {
    const socket = await this.socketFactory(url);
    this.socket = socket;
    await waitForOpen(socket, this.openTimeoutMs);
    const helloWait = this.#readHello(socket);
    try {
      socket.send(encodeFrame({ clientHello: {
        clientId: this.clientId, clientRunId: this.clientRunId,
        protocolVersion: { major: 1, minor: 1, patch: 2 }, clientName: "codex-remote-web", clientVersion: "0.1.0",
      } }));
    } catch (error) {
      helloWait.cancel(error);
      // Observe the cancelled promise here so a synchronous send failure does
      // not leave an unhandled rejection behind the caller's real error.
      await helloWait.promise.catch(() => {});
      throw error;
    }
    this.hello = await helloWait.promise;
    add(socket, "message", this.#message);
    add(socket, "close", this.#closed);
    add(socket, "error", this.#errored);
    return this.hello;
  }

  #readHello(socket) {
    let cleanup = () => {};
    let cancel = () => {};
    const promise = new Promise((resolve, reject) => {
      const message = (event) => {
        cleanup();
        try {
          const frame = decodeFrame(event.data);
          if (framePayload(frame) !== "serverHello") throw new Error("first Host frame is not ServerHello");
          const hello = frame.serverHello;
          if (!hello.connectionId || !hello.hostId || !hello.hostRunId || !hello.runtime || !hello.capabilities) throw new Error("ServerHello is incomplete");
          if (hello.protocolVersion?.major !== 1 || hello.protocolVersion?.minor !== 1 || hello.protocolVersion?.patch !== 2) throw new Error("Host protocol must be 1.1.2");
          if (!hello.heartbeatIntervalMs || !hello.connectionTimeoutMs || !hello.maxFrameBytes) throw new Error("ServerHello timing and frame limits must be nonzero");
          if (BigInt(hello.connectionTimeoutMs) <= BigInt(hello.heartbeatIntervalMs)) throw new Error("connection timeout must exceed heartbeat interval");
		  const workspace = hello.capabilities.workspace;
		  if (workspace && (!workspace.maxTextFileBytes || !workspace.maxInlineUploadBytes || !workspace.maxInlineDownloadBytes || !workspace.maxArchiveExpandedBytes || !workspace.maxArchiveEntryCount)) throw new Error("workspace capability limits must all be nonzero");
          resolve(hello);
        } catch (error) { reject(error); }
      };
      const closed = () => { cleanup(); reject(new Error("Host closed before ServerHello")); };
      const failed = () => { cleanup(); reject(new Error("Host WebSocket failed before ServerHello")); };
      const timer = setTimeout(() => { cleanup(); reject(new Error("ServerHello timed out")); }, this.helloTimeoutMs);
      cleanup = () => {
        clearTimeout(timer); remove(socket, "message", message); remove(socket, "close", closed); remove(socket, "error", failed);
      };
      cancel = (error) => { cleanup(); reject(error); };
      add(socket, "message", message); add(socket, "close", closed); add(socket, "error", failed);
    });
    return { promise, cancel };
  }

  #message = (message) => {
    try {
      if (typeof message.data === "string" && this.hello?.maxFrameBytes && BigInt(new TextEncoder().encode(message.data).length) > BigInt(this.hello.maxFrameBytes)) {
        throw new Error("Host frame exceeds advertised maximum");
      }
      const frame = decodeFrame(message.data);
      const payload = framePayload(frame);
      if (payload === "response") this.#response(frame.response);
      else if (payload === "event") this.onEvent?.(frame.event, this.hello.hostRunId);
      else if (payload === "ping") this.send({ pong: { nonce: frame.ping.nonce, pingSentAtUnixMs: frame.ping.sentAtUnixMs, pongSentAtUnixMs: String(this.now()), foregroundCodexIds: this.getForegroundCodexIds() } });
      else if (payload === "close") this.close(new Error(frame.close.message || "Host closed the protocol connection"));
      else if (payload !== "pong") throw new Error(`unexpected Host frame ${payload}`);
    } catch (error) { this.close(error); }
  };

  #response(response) {
    if (!response?.requestId) throw new Error("Host response has no requestId");
    const pending = this.pending.get(response.requestId);
    if (!pending) {
      const retiredOperation = this.retired.get(response.requestId);
      if (!retiredOperation) throw new Error(`unknown or duplicate requestId ${response.requestId}`);
      this.retired.delete(response.requestId);
      const lateResult = responseResult(response);
      if (lateResult !== "error" && lateResult !== retiredOperation) throw new Error(`late response payload mismatch for ${retiredOperation}`);
      return;
    }
    this.pending.delete(response.requestId);
    clearTimeout(pending.timer);
    const result = responseResult(response);
    if (result === "error") pending.reject(new RPCError(response.error));
    else if (result !== pending.operation) pending.reject(new Error(`response payload mismatch for ${pending.operation}`));
    else pending.resolve(response[result]);
  }

  #closed = () => this.close(new Error("Host connection closed"));
  #errored = () => this.close(new Error("Host WebSocket failed"));

  send(frame) {
    if (!this.socket || this.socket.readyState !== 1) throw new Error("not connected");
    const raw = encodeFrame(frame);
    if (this.hello?.maxFrameBytes && BigInt(new TextEncoder().encode(raw).length) > BigInt(this.hello.maxFrameBytes)) throw new Error("encoded frame exceeds Host maximum");
    this.socket.send(raw);
  }

  setForegroundCodexIds(ids) {
    this.foregroundCodexIds = [...new Set((ids || []).filter((id) => typeof id === "string" && id !== ""))].sort();
  }

  getForegroundCodexIds() { return [...this.foregroundCodexIds]; }

  request(operation, payload, requestId) {
    if (this.pending.has(requestId) || this.retired.has(requestId)) return Promise.reject(new Error(`requestId already in flight or awaiting a late response: ${requestId}`));
    return new Promise((resolve, reject) => {
      const timer = setTimeout(() => {
        this.pending.delete(requestId);
        this.retired.delete(requestId);
        this.retired.set(requestId, operation);
        while (this.retired.size > this.retiredRequestLimit) this.retired.delete(this.retired.keys().next().value);
        reject(new Error(`${operation} timed out`));
      }, this.requestTimeoutMs);
      this.pending.set(requestId, { operation, resolve, reject, timer });
      try {
        this.send({ request: { requestId, sentAtUnixMs: String(this.now()), [operation]: payload || {} } });
      } catch (error) {
        clearTimeout(timer); this.pending.delete(requestId); reject(error);
      }
    });
  }

  close(error = null) {
    if (this.closed) return;
    this.closed = true;
    if (this.socket) {
      remove(this.socket, "message", this.#message); remove(this.socket, "close", this.#closed); remove(this.socket, "error", this.#errored);
      try { this.socket.close(1000, "client closing"); } catch { /* already closed */ }
    }
    for (const pending of this.pending.values()) { clearTimeout(pending.timer); pending.reject(error || new Error("disconnected")); }
    this.pending.clear();
    this.retired.clear();
    this.onClose?.(error);
  }
}
