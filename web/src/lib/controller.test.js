import { afterEach, describe, expect, it, vi } from "vitest";
import { createCodexRemoteController } from "./controller.js";

const serverHello = {
  serverHello: {
    connectionId: "connection", hostId: "host", hostRunId: "same-run",
    protocolVersion: { major: 1, minor: 0 }, hostVersion: "demo", hostStatus: "HOST_STATUS_READY",
    runtime: { status: "RUNTIME_STATUS_READY" }, capabilities: { maxWatchesPerConnection: 10 },
    heartbeatIntervalMs: "1000", connectionTimeoutMs: "3000", maxFrameBytes: "100000",
  },
};

class HostSocket {
  constructor(watchLog, delayWatch = false, historyReplies = []) {
    this.readyState = 1; this.listeners = {}; this.watchLog = watchLog; this.delayWatch = delayWatch;
    this.historyReplies = [...historyReplies];
  }
  addEventListener(name, listener) { (this.listeners[name] ||= new Set()).add(listener); }
  removeEventListener(name, listener) { this.listeners[name]?.delete(listener); }
  emit(name, value = {}) { for (const listener of [...(this.listeners[name] || [])]) listener(value); }
  send(raw) {
    const frame = JSON.parse(raw);
    if (frame.clientHello) return this.emit("message", { data: JSON.stringify(serverHello) });
    if (!frame.request) return;
    const request = frame.request;
    const operation = Object.keys(request).find((key) => !["requestId", "sentAtUnixMs", "deadlineUnixMs"].includes(key));
    let result;
    if (operation === "getHost") result = { host: { hostId: "host", status: "HOST_STATUS_READY", runtime: { status: "RUNTIME_STATUS_READY" } }, capabilities: {} };
    else if (operation === "listCodexes") result = { codexes: [{ codexId: "c", status: "CODEX_STATUS_RUNNING" }], page: {} };
    else if (operation === "listHistory") {
      const reply = this.historyReplies.shift();
      if (reply?.error) {
        this.emit("message", { data: JSON.stringify({ response: { requestId: request.requestId, respondedAtUnixMs: "1", error: reply.error } }) });
        return;
      }
      result = reply || { history: { codexId: "c", turns: [], page: {}, historyComplete: true } };
    }
    else if (operation === "watchCodex") {
      this.watchLog.push(request.watchCodex);
      result = request.watchCodex.afterHostRunId
        ? { codexId: "c", mode: "WATCH_MODE_RESUMED", headEventSeq: "7", replayFromEventSeq: "8" }
        : { codexId: "c", mode: "WATCH_MODE_RESET", headEventSeq: "7", resetReason: "WATCH_RESET_REASON_INITIAL_WATCH", resetView: { codex: { codexId: "c", status: "CODEX_STATUS_RUNNING" }, headEventSeq: "7", pendingRequests: [] } };
      if (this.delayWatch) {
        this.releaseWatch = () => this.emit("message", { data: JSON.stringify({ response: { requestId: request.requestId, respondedAtUnixMs: "1", [operation]: result } }) });
        return;
      }
    } else throw new Error(`unexpected operation ${operation}`);
    this.emit("message", { data: JSON.stringify({ response: { requestId: request.requestId, respondedAtUnixMs: "1", [operation]: result } }) });
  }
  close() { this.readyState = 3; }
}

describe("controller reconnect", () => {
  afterEach(() => vi.useRealTimers());

  it("re-watches with the paired cursor after a same-Host-run reconnect", async () => {
    vi.useFakeTimers();
    const watchLog = [];
    const sockets = [];
    const controller = createCodexRemoteController({
      storage: null,
      socketFactory: () => { const socket = new HostSocket(watchLog); sockets.push(socket); return socket; },
    });
    await controller.connect({ url: "ws://127.0.0.1/connect" });
    expect(watchLog).toEqual([{ codexId: "c" }]);
    sockets[0].emit("close");
    await vi.advanceTimersByTimeAsync(500);
    for (let i = 0; i < 20 && controller.getState().connection.status !== "connected"; i += 1) await Promise.resolve();
    expect(sockets).toHaveLength(2);
    expect(watchLog).toEqual([
      { codexId: "c" },
      { codexId: "c", afterEventSeq: "7", afterHostRunId: "same-run" },
    ]);
    expect(controller.getState().viewsByCodex.c.headEventSeq).toBe("7");
    controller.dispose();
  });

  it("shares one Watch in flight and cannot overwrite an intervening event with a duplicate RESET", async () => {
    const watchLog = [];
    const socket = new HostSocket(watchLog, true);
    const controller = createCodexRemoteController({ storage: null, socketFactory: () => socket });
    const connecting = controller.connect({ url: "ws://127.0.0.1/connect" });
    for (let i = 0; i < 20 && !socket.releaseWatch; i += 1) await Promise.resolve();
    expect(watchLog).toHaveLength(1);
    const first = controller.watchCodex("c");
    const second = controller.watchCodex("c");
    expect(first).toBe(second);
    expect(watchLog).toHaveLength(1);
    socket.releaseWatch();
    await connecting;
    socket.emit("message", { data: JSON.stringify({ event: {
      codexId: "c", eventSeq: "8", occurredAtUnixMs: "8",
      codexUpdated: { codex: { codexId: "c", title: "after reset", status: "CODEX_STATUS_RUNNING" } },
    } }) });
    await controller.watchCodex("c");
    expect(watchLog).toHaveLength(1);
    expect(controller.getState().viewsByCodex.c.title).toBeUndefined();
    expect(controller.getState().viewsByCodex.c.codex.title).toBe("after reset");
    expect(controller.getState().viewsByCodex.c.headEventSeq).toBe("8");
    controller.dispose();
  });

  it("treats the exact unmaterialized includeTurns error as empty history, then replaces it on refresh", async () => {
    const unmaterialized = {
      code: "ERROR_CODE_INVALID_REQUEST",
      message: "APP-SERVER RPC ERROR -32600: THREAD c IS NOT MATERIALIZED YET; INCLUDETURNS IS UNAVAILABLE BEFORE FIRST USER MESSAGE",
    };
    const materializedHistory = {
      history: {
        codexId: "c", historyComplete: true, page: {},
        turns: [{ turnId: "turn-1", status: "TURN_STATUS_COMPLETED", items: [] }],
      },
    };
    const socket = new HostSocket([], false, [{ error: unmaterialized }, materializedHistory]);
    const controller = createCodexRemoteController({ storage: null, socketFactory: () => socket });

    await controller.connect({ url: "ws://127.0.0.1/connect" });
    expect(controller.getState().historyByCodex.c).toEqual({
      codexId: "c", turns: [], historyComplete: true, loading: false, error: null, nextPageToken: "",
    });
    expect(controller.getState().rpcErrors).toEqual([]);

    await expect(controller.refreshHistory("c")).resolves.toEqual(materializedHistory.history);
    expect(controller.getState().historyByCodex.c.turns).toEqual(materializedHistory.history.turns);
    expect(controller.getState().historyByCodex.c.error).toBeNull();
    controller.dispose();
  });

  it("still records, displays, and throws a similar but different ListHistory error", async () => {
    const initialHistory = { history: { codexId: "c", turns: [], page: {}, historyComplete: true } };
    const differentError = {
      code: "ERROR_CODE_INVALID_REQUEST",
      message: "thread c is not materialized yet; includeTurns failed for another reason",
    };
    const socket = new HostSocket([], false, [initialHistory, { error: differentError }]);
    const controller = createCodexRemoteController({ storage: null, socketFactory: () => socket });
    await controller.connect({ url: "ws://127.0.0.1/connect" });

    await expect(controller.refreshHistory("c")).rejects.toThrow(differentError.message);
    expect(controller.getState().historyByCodex.c.error).toBe(differentError.message);
    expect(controller.getState().rpcErrors).toMatchObject([{ operation: "listHistory", message: differentError.message }]);
    controller.dispose();
  });
});
