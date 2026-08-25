import React from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { afterEach, describe, expect, it, vi } from "vitest";
import { TurnView } from "../components/Timeline.jsx";
import { createCodexRemoteController } from "./controller.js";
import { acceptWatch, applyEvent, handoffRetainedTurn, mergeHistorySnapshots, mergeTurnSnapshots } from "./reducer.js";

const hello = {
  serverHello: {
    connectionId: "connection", hostId: "host", hostRunId: "run",
    protocolVersion: { major: 1, minor: 1, patch: 2 }, hostVersion: "demo",
    hostStatus: "HOST_STATUS_READY", runtime: { status: "RUNTIME_STATUS_READY" },
    capabilities: { maxWatchesPerConnection: 10 }, heartbeatIntervalMs: "1000",
    connectionTimeoutMs: "3000", maxFrameBytes: "100000",
  },
};

function reset() {
  return acceptWatch(undefined, {
    codexId: "c", mode: "WATCH_MODE_RESET", headEventSeq: "0",
    resetReason: "WATCH_RESET_REASON_INITIAL_WATCH",
    resetView: { codex: { codexId: "c", status: "CODEX_STATUS_IDLE" }, headEventSeq: "0", pendingRequests: [] },
  }, { codexId: "c" }, "run");
}

function event(sequence, body) {
  return { codexId: "c", eventSeq: String(sequence), occurredAtUnixMs: String(sequence), ...body };
}

function terminalEntry(status = "TURN_STATUS_COMPLETED") {
  let entry = reset();
  entry = applyEvent(entry, event(1, { turnUpdated: { turnId: "t1", status: "TURN_STATUS_RUNNING" } }), "run");
  entry = applyEvent(entry, event(2, { itemStarted: { item: { itemId: "answer", turnId: "t1", status: "ITEM_STATUS_RUNNING", agentMessage: { text: "live" } } } }), "run");
  return applyEvent(entry, event(3, { turnUpdated: { turnId: "t1", status } }), "run");
}

class DeferredHistorySocket {
  constructor() {
    this.readyState = 1;
    this.listeners = {};
    this.historyRequests = [];
    this.historyCount = 0;
  }
  addEventListener(name, listener) { (this.listeners[name] ||= new Set()).add(listener); }
  removeEventListener(name, listener) { this.listeners[name]?.delete(listener); }
  emit(name, value = {}) { for (const listener of [...(this.listeners[name] || [])]) listener(value); }
  reply(request, operation, result) {
    this.emit("message", { data: JSON.stringify({ response: { requestId: request.requestId, respondedAtUnixMs: "1", [operation]: result } }) });
  }
  send(raw) {
    const frame = JSON.parse(raw);
    if (frame.clientHello) { this.emit("message", { data: JSON.stringify(hello) }); return; }
    if (!frame.request) return;
    const request = frame.request;
    const operation = Object.keys(request).find((key) => !["requestId", "sentAtUnixMs", "deadlineUnixMs"].includes(key));
    if (operation === "getHost") this.reply(request, operation, { host: { hostId: "host", status: "HOST_STATUS_READY", runtime: { status: "RUNTIME_STATUS_READY" } }, capabilities: {} });
    else if (operation === "listCodexes") this.reply(request, operation, { codexes: [{ codexId: "c", status: "CODEX_STATUS_IDLE" }], page: {} });
    else if (operation === "watchCodex") this.reply(request, operation, {
      codexId: "c", mode: "WATCH_MODE_RESET", headEventSeq: "0",
      resetReason: "WATCH_RESET_REASON_INITIAL_WATCH",
      resetView: { codex: { codexId: "c", status: "CODEX_STATUS_IDLE" }, headEventSeq: "0", pendingRequests: [] },
    });
    else if (operation === "listHistory") {
      this.historyCount += 1;
      if (this.historyCount === 1) this.reply(request, operation, { history: { codexId: "c", turns: [], historyComplete: true, page: {} } });
      else this.historyRequests.push(request);
    } else throw new Error(`unexpected operation ${operation}`);
  }
  pushEvent(value) { this.emit("message", { data: JSON.stringify({ event: value }) }); }
  resolveHistory(history) {
    const request = this.historyRequests.shift();
    if (!request) throw new Error("no pending history request");
    this.reply(request, "listHistory", { history });
  }
  resolveHistoryAt(index, history) {
    const [request] = this.historyRequests.splice(index, 1);
    if (!request) throw new Error(`no pending history request at ${index}`);
    this.reply(request, "listHistory", { history });
  }
  rejectHistory(message = "history unavailable") {
    const request = this.historyRequests.shift();
    if (!request) throw new Error("no pending history request");
    this.emit("message", { data: JSON.stringify({ response: { requestId: request.requestId, respondedAtUnixMs: "1", error: { code: "ERROR_CODE_INTERNAL_ERROR", message } } }) });
  }
  rejectHistoryAt(index, message = "history unavailable") {
    const [request] = this.historyRequests.splice(index, 1);
    if (!request) throw new Error(`no pending history request at ${index}`);
    this.emit("message", { data: JSON.stringify({ response: { requestId: request.requestId, respondedAtUnixMs: "1", error: { code: "ERROR_CODE_INTERNAL_ERROR", message } } }) });
  }
  close() { this.readyState = 3; }
}

async function setupController() {
  const socket = new DeferredHistorySocket();
  const controller = createCodexRemoteController({ storage: null, socketFactory: () => socket });
  await controller.connect({ url: "ws://127.0.0.1/connect" });
  return { controller, socket };
}

function finishLiveTurn(socket, status = "TURN_STATUS_COMPLETED") {
  socket.pushEvent(event(1, { turnUpdated: { turnId: "t1", status: "TURN_STATUS_RUNNING" } }));
  socket.pushEvent(event(2, { itemStarted: { item: { itemId: "answer", turnId: "t1", status: "ITEM_STATUS_RUNNING", agentMessage: { text: "hello" } } } }));
  socket.pushEvent(event(3, { itemDelta: { turnId: "t1", itemId: "answer", chunkSeq: "1", text: " world" } }));
  socket.pushEvent(event(4, { turnUpdated: { turnId: "t1", status } }));
}

async function settle() {
  await Promise.resolve();
  await Promise.resolve();
}

describe("terminal live/history handoff", () => {
  afterEach(() => vi.restoreAllMocks());

  it("keeps live content and its terminal status until history materializes it", () => {
    const entry = terminalEntry();
    expect(entry.view.activeTurn).toMatchObject({ turnId: "t1", status: "TURN_STATUS_COMPLETED" });
    expect(entry.view.activeTurn.items[0].agentMessage.text).toBe("live");
    expect(entry.view.codex).toMatchObject({ status: "CODEX_STATUS_IDLE", activeTurnId: "" });
    expect(handoffRetainedTurn(entry.view, { turns: [] }).handedOff).toBe(false);
  });

  it.each([
    ["TURN_STATUS_COMPLETED", "任务完成"],
    ["TURN_STATUS_FAILED", "任务失败"],
    ["TURN_STATUS_INTERRUPTED", "已停止"],
  ])("renders retained %s snapshots as terminal", (status, label) => {
    const html = renderToStaticMarkup(React.createElement(TurnView, { turn: terminalEntry(status).view.activeTurn, onStop: () => {} }));
    expect(html).toContain(label);
    expect(html).not.toContain("Codex 正在工作");
    expect(html).not.toContain("■ 停止");
  });

  it("atomically hands the retained turn to matching history without duplication", async () => {
    const { controller, socket } = await setupController();
    finishLiveTurn(socket);
    expect(controller.getState().viewsByCodex.c.activeTurn.items[0].agentMessage.text).toBe("hello world");
    expect(controller.getState().historyByCodex.c.turns).toEqual([]);
    socket.resolveHistory({ codexId: "c", turns: [{ turnId: "t1", status: "TURN_STATUS_COMPLETED", items: [{ itemId: "answer", turnId: "t1", agentMessage: { text: "hello world" } }] }], historyComplete: true, page: {} });
    await settle();
    const state = controller.getState();
    expect(state.viewsByCodex.c.activeTurn).toBeUndefined();
    expect(state.historyByCodex.c.turns.map((turn) => turn.turnId)).toEqual(["t1"]);
    controller.dispose();
  });

  it("keeps live-only command and tool items while appending a history-only final answer", () => {
    const live = {
      turnId: "t1", status: "TURN_STATUS_COMPLETED", items: [
        { itemId: "command", turnId: "t1", status: "ITEM_STATUS_RUNNING", command: { argv: ["go", "test"], output: "long live output" } },
        { itemId: "tool", turnId: "t1", status: "ITEM_STATUS_COMPLETED", tool: { toolName: "shell", summary: "ran tests" } },
      ],
    };
    const historical = {
      turnId: "t1", status: "TURN_STATUS_COMPLETED", items: [
        { itemId: "command", turnId: "t1", status: "ITEM_STATUS_COMPLETED", command: { output: "", hasExitCode: true, exitCode: 0 } },
        { itemId: "final", turnId: "t1", status: "ITEM_STATUS_COMPLETED", agentMessage: { text: "All tests passed." } },
      ],
    };
    const merged = mergeTurnSnapshots(live, historical);
    expect(merged.items.map((item) => item.itemId)).toEqual(["command", "tool", "final"]);
    expect(merged.items[0]).toMatchObject({ status: "ITEM_STATUS_COMPLETED", command: { output: "long live output", hasExitCode: true, exitCode: 0 } });
    expect(new Set(merged.items.map((item) => item.itemId)).size).toBe(3);
  });

  it("does not regress matching text/output but accepts a more complete incoming item", () => {
    const live = { turnId: "t1", items: [{ itemId: "command", turnId: "t1", status: "ITEM_STATUS_RUNNING", command: { output: "123456" } }] };
    const shorter = mergeTurnSnapshots(live, { turnId: "t1", items: [{ itemId: "command", turnId: "t1", status: "ITEM_STATUS_COMPLETED", command: { output: "123", hasExitCode: true, exitCode: 1 } }] });
    expect(shorter.items[0]).toMatchObject({ status: "ITEM_STATUS_COMPLETED", command: { output: "123456", hasExitCode: true, exitCode: 1 } });
    const longer = mergeTurnSnapshots(shorter, { turnId: "t1", items: [{ itemId: "command", turnId: "t1", status: "ITEM_STATUS_COMPLETED", command: { output: "123456789", hasExitCode: true, exitCode: 0 } }] });
    expect(longer.items[0]).toMatchObject({ command: { output: "123456789", exitCode: 0 } });
    expect(longer.items).toHaveLength(1);
  });

  it.each(["ITEM_STATUS_RUNNING", "ITEM_STATUS_UNSPECIFIED", ""])(
    "does not regress terminal turn/item status when stale history carries %s",
    (itemStatus) => {
      const existing = {
        turnId: "t1", status: "TURN_STATUS_COMPLETED", items: [
          { itemId: "command", turnId: "t1", status: "ITEM_STATUS_COMPLETED", command: { output: "complete output", hasExitCode: true, exitCode: 0 } },
        ],
      };
      const stale = {
        turnId: "t1", status: "TURN_STATUS_RUNNING", items: [
          { itemId: "command", turnId: "t1", status: itemStatus, command: { output: "" } },
        ],
      };
      const merged = mergeTurnSnapshots(existing, stale);
      expect(merged.status).toBe("TURN_STATUS_COMPLETED");
      expect(merged.items[0]).toMatchObject({
        status: "ITEM_STATUS_COMPLETED",
        command: { output: "complete output", hasExitCode: true, exitCode: 0 },
      });
    },
  );

  it("allows an explicit incoming terminal status to complete a running turn and item", () => {
    const running = {
      turnId: "t1", status: "TURN_STATUS_RUNNING", items: [
        { itemId: "command", turnId: "t1", status: "ITEM_STATUS_RUNNING", command: { output: "live" } },
      ],
    };
    const completed = {
      turnId: "t1", status: "TURN_STATUS_COMPLETED", items: [
        { itemId: "command", turnId: "t1", status: "ITEM_STATUS_COMPLETED", command: { output: "live complete", hasExitCode: true, exitCode: 0 } },
      ],
    };
    const merged = mergeTurnSnapshots(running, completed);
    expect(merged.status).toBe("TURN_STATUS_COMPLETED");
    expect(merged.items[0]).toMatchObject({ status: "ITEM_STATUS_COMPLETED", command: { output: "live complete", hasExitCode: true, exitCode: 0 } });
    const canonicalCorrection = mergeTurnSnapshots(merged, {
      turnId: "t1", status: "TURN_STATUS_INTERRUPTED", items: [
        { itemId: "command", turnId: "t1", status: "ITEM_STATUS_CANCELLED", command: {} },
      ],
    });
    expect(canonicalCorrection.status).toBe("TURN_STATUS_INTERRUPTED");
    expect(canonicalCorrection.items[0].status).toBe("ITEM_STATUS_CANCELLED");
  });

  it("keeps streamed command output when ItemCompleted is sparse", () => {
    let entry = reset();
    entry = applyEvent(entry, event(1, { turnUpdated: { turnId: "t1", status: "TURN_STATUS_RUNNING" } }), "run");
    entry = applyEvent(entry, event(2, { itemStarted: { item: { itemId: "command", turnId: "t1", status: "ITEM_STATUS_RUNNING", command: { argv: ["go", "test"], output: "start" } } } }), "run");
    entry = applyEvent(entry, event(3, { itemDelta: { turnId: "t1", itemId: "command", chunkSeq: "1", commandOutput: { text: " streamed output" } } }), "run");
    entry = applyEvent(entry, event(4, { itemCompleted: { item: { itemId: "command", turnId: "t1", status: "ITEM_STATUS_COMPLETED", command: { output: "" } } } }), "run");
    expect(entry.view.activeTurn.items[0]).toMatchObject({
      status: "ITEM_STATUS_COMPLETED",
      command: { argv: ["go", "test"], output: "start streamed output" },
    });
  });

  it("keeps richer tool fields across a sparse ItemUpdated", () => {
    let entry = reset();
    entry = applyEvent(entry, event(1, { itemStarted: { item: { itemId: "tool", turnId: "t1", status: "ITEM_STATUS_RUNNING", tool: { toolName: "shell", summary: "detailed live summary", resultSummary: "complete live result" } } } }), "run");
    entry = applyEvent(entry, event(2, { itemUpdated: { item: { itemId: "tool", turnId: "t1", status: "ITEM_STATUS_COMPLETED", tool: { summary: "short", resultSummary: "" } } } }), "run");
    expect(entry.view.activeTurn.items[0]).toMatchObject({
      status: "ITEM_STATUS_COMPLETED",
      tool: { toolName: "shell", summary: "detailed live summary", resultSummary: "complete live result" },
    });
  });

  it("lets a more complete ItemCompleted add exit fields and longer output", () => {
    let entry = reset();
    entry = applyEvent(entry, event(1, { itemStarted: { item: { itemId: "command", turnId: "t1", status: "ITEM_STATUS_RUNNING", command: { argv: ["false"], output: "short" } } } }), "run");
    entry = applyEvent(entry, event(2, { itemCompleted: { item: { itemId: "command", turnId: "t1", status: "ITEM_STATUS_COMPLETED", command: { output: "longer completed output", hasExitCode: true, exitCode: 1 } } } }), "run");
    expect(entry.view.activeTurn.items[0]).toMatchObject({
      status: "ITEM_STATUS_COMPLETED",
      command: { argv: ["false"], output: "longer completed output", hasExitCode: true, exitCode: 1 },
    });
  });

  it("unions old and new history turns without duplicating matching IDs", () => {
    const oldHistory = { codexId: "c", turns: [{ turnId: "old", items: [] }, { turnId: "same", items: [{ itemId: "live", turnId: "same", tool: { summary: "kept" } }] }] };
    const incoming = { codexId: "c", turns: [{ turnId: "same", status: "TURN_STATUS_COMPLETED", items: [] }, { turnId: "new", items: [] }] };
    const merged = mergeHistorySnapshots(oldHistory, incoming);
    expect(merged.turns.map((turn) => turn.turnId)).toEqual(["old", "same", "new"]);
    expect(merged.turns[1].items[0].tool.summary).toBe("kept");
  });

  it("retains the terminal snapshot when history is delayed, missing, or fails", async () => {
    const delayed = await setupController();
    finishLiveTurn(delayed.socket);
    await settle();
    expect(delayed.controller.getState().viewsByCodex.c.activeTurn.turnId).toBe("t1");
    delayed.socket.resolveHistory({ codexId: "c", turns: [], historyComplete: true, page: {} });
    await settle();
    expect(delayed.controller.getState().viewsByCodex.c.activeTurn.turnId).toBe("t1");
    const failing = delayed.controller.refreshHistory("c");
    delayed.socket.rejectHistory();
    await expect(failing).rejects.toThrow("history unavailable");
    expect(delayed.controller.getState().viewsByCodex.c.activeTurn.turnId).toBe("t1");
    delayed.controller.dispose();
  });

  it("does not let an old history response clear a newer running turn", async () => {
    const { controller, socket } = await setupController();
    finishLiveTurn(socket);
    socket.pushEvent(event(5, { turnUpdated: { turnId: "t2", status: "TURN_STATUS_RUNNING" } }));
    socket.resolveHistory({ codexId: "c", turns: [{ turnId: "t1", status: "TURN_STATUS_COMPLETED", items: [] }], historyComplete: true, page: {} });
    await settle();
    expect(controller.getState().viewsByCodex.c.activeTurn).toMatchObject({ turnId: "t2", status: "TURN_STATUS_RUNNING" });
    expect(controller.getState().viewsByCodex.c.codex).toMatchObject({ status: "CODEX_STATUS_RUNNING", activeTurnId: "t2" });
    controller.dispose();
  });

  it("keeps enriched live items across a second thinner history refresh", async () => {
    const { controller, socket } = await setupController();
    socket.pushEvent(event(1, { turnUpdated: { turnId: "t1", status: "TURN_STATUS_RUNNING" } }));
    socket.pushEvent(event(2, { itemStarted: { item: { itemId: "command", turnId: "t1", status: "ITEM_STATUS_RUNNING", command: { argv: ["go", "test"], output: "live command output" } } } }));
    socket.pushEvent(event(3, { itemCompleted: { item: { itemId: "tool", turnId: "t1", status: "ITEM_STATUS_COMPLETED", tool: { toolName: "shell", summary: "ran tests" } } } }));
    socket.pushEvent(event(4, { turnUpdated: { turnId: "t1", status: "TURN_STATUS_COMPLETED" } }));
    const thin = { codexId: "c", turns: [{ turnId: "t1", status: "TURN_STATUS_COMPLETED", items: [{ itemId: "final", turnId: "t1", status: "ITEM_STATUS_COMPLETED", agentMessage: { text: "done" } }] }], historyComplete: true, page: {} };
    socket.resolveHistory(thin);
    await settle();
    expect(controller.getState().historyByCodex.c.turns[0].items.map((item) => item.itemId)).toEqual(["command", "tool", "final"]);
    const refresh = controller.refreshHistory("c");
    socket.resolveHistory(thin);
    await refresh;
    const items = controller.getState().historyByCodex.c.turns[0].items;
    expect(items.map((item) => item.itemId)).toEqual(["command", "tool", "final"]);
    expect(items[0].command.output).toBe("live command output");
    controller.dispose();
  });

  it("uses the newest same-Codex history response when requests finish in reverse order", async () => {
    const { controller, socket } = await setupController();
    finishLiveTurn(socket);
    const newer = controller.refreshHistory("c");
    expect(socket.historyRequests).toHaveLength(2);
    const materialized = { codexId: "c", turns: [{ turnId: "t1", status: "TURN_STATUS_COMPLETED", items: [] }], historyComplete: true, page: {} };
    socket.resolveHistoryAt(1, materialized);
    await newer;
    expect(controller.getState().viewsByCodex.c.activeTurn).toBeUndefined();
    expect(controller.getState().historyByCodex.c.turns).toHaveLength(1);
    expect(controller.getState().historyByCodex.c.turns[0]).toMatchObject({ turnId: "t1", status: "TURN_STATUS_COMPLETED" });
    socket.resolveHistoryAt(0, { codexId: "c", turns: [], historyComplete: true, page: {} });
    await settle();
    expect(controller.getState().historyByCodex.c.turns).toHaveLength(1);
    expect(controller.getState().historyByCodex.c.turns[0]).toMatchObject({ turnId: "t1", status: "TURN_STATUS_COMPLETED" });
    expect(controller.getState().viewsByCodex.c.activeTurn).toBeUndefined();
    controller.dispose();
  });

  it("does not let a stale history error overwrite a newer success", async () => {
    const { controller, socket } = await setupController();
    const stale = controller.refreshHistory("c");
    const latest = controller.refreshHistory("c");
    const materialized = { codexId: "c", turns: [{ turnId: "new", status: "TURN_STATUS_COMPLETED", items: [] }], historyComplete: true, page: {} };
    socket.resolveHistoryAt(1, materialized);
    await latest;
    socket.rejectHistoryAt(0, "stale failure");
    await expect(stale).rejects.toThrow("stale failure");
    expect(controller.getState().historyByCodex.c).toMatchObject({ turns: materialized.turns, error: null, loading: false });
    expect(controller.getState().rpcErrors).toEqual([]);
    controller.dispose();
  });

  it.each([
    ["TURN_STATUS_COMPLETED", "CODEX_STATUS_IDLE"],
    ["TURN_STATUS_FAILED", "CODEX_STATUS_ERROR"],
    ["TURN_STATUS_INTERRUPTED", "CODEX_STATUS_IDLE"],
  ])("does not turn retained %s back into running when a pending request resolves", (status, codexStatus) => {
    let entry = reset();
    entry = applyEvent(entry, event(1, { turnUpdated: { turnId: "t1", status: "TURN_STATUS_RUNNING" } }), "run");
    entry = applyEvent(entry, event(2, { pendingRequestUpdated: { request: { approval: { approvalId: "a1", turnId: "t1", status: "APPROVAL_STATUS_PENDING" } } } }), "run");
    entry = applyEvent(entry, event(3, { turnUpdated: { turnId: "t1", status } }), "run");
    entry = applyEvent(entry, event(4, { pendingRequestUpdated: { request: { approval: { approvalId: "a1", turnId: "t1", status: "APPROVAL_STATUS_CANCELLED" } } } }), "run");
    expect(entry.view.activeTurn.status).toBe(status);
    expect(entry.view.codex).toMatchObject({ status: codexStatus, activeTurnId: "" });
  });
});
