import { describe, expect, it } from "vitest";
import { acceptWatch, applyEvent } from "./reducer.js";

function reset() {
  return acceptWatch(undefined, {
    codexId: "c", mode: "WATCH_MODE_RESET", headEventSeq: "0",
    resetReason: "WATCH_RESET_REASON_INITIAL_WATCH",
    resetView: { codex: { codexId: "c", status: "CODEX_STATUS_IDLE" }, headEventSeq: "0", pendingRequests: [] },
  }, { codexId: "c" }, "run");
}

function event(eventSeq, body) {
  return { codexId: "c", eventSeq: String(eventSeq), occurredAtUnixMs: String(eventSeq * 10), ...body };
}

describe("CurrentView reducer", () => {
  it("applies all eight canonical event variants", () => {
    let entry = reset();
    const events = [
      event(1, { codexUpdated: { codex: { codexId: "c", title: "Demo", status: "CODEX_STATUS_IDLE" } } }),
      event(2, { turnUpdated: { turnId: "t", status: "TURN_STATUS_RUNNING", startedAtUnixMs: "20" } }),
      event(3, { itemStarted: { item: { itemId: "i", turnId: "t", status: "ITEM_STATUS_RUNNING", agentMessage: { text: "a" } } } }),
      event(4, { itemDelta: { turnId: "t", itemId: "i", chunkSeq: "1", text: "b" } }),
      event(5, { itemUpdated: { item: { itemId: "i", turnId: "t", status: "ITEM_STATUS_RUNNING", agentMessage: { text: "abc" } } } }),
      event(6, { itemCompleted: { item: { itemId: "cmd", turnId: "t", status: "ITEM_STATUS_COMPLETED", command: { argv: ["true"], hasExitCode: true } } } }),
      event(7, { pendingRequestUpdated: { request: { userInput: { userInputRequestId: "u", turnId: "t", questions: [] } } } }),
      event(8, { warningRaised: { warning: { code: "WARNING_CODE_RUNTIME_RESTARTED", message: "restarted" } } }),
    ];
    for (const next of events) entry = applyEvent(entry, next, "run");
    expect(entry.view.headEventSeq).toBe("8");
    expect(entry.view.activeTurn.items).toHaveLength(2);
    expect(entry.view.activeTurn.items[0].agentMessage.text).toBe("abc");
    expect(entry.view.codex.status).toBe("CODEX_STATUS_WAITING_FOR_USER_INPUT");
    expect(entry.view.codex.warnings[0].message).toBe("restarted");
  });

  it("ignores duplicate events and rejects event and item chunk gaps", () => {
    let entry = reset();
    entry = applyEvent(entry, event(1, { itemDelta: { turnId: "t", itemId: "i", chunkSeq: "1", text: "a" } }), "run");
    expect(applyEvent(entry, event(1, { itemDelta: { turnId: "t", itemId: "i", chunkSeq: "1", text: "a" } }), "run")).toBe(entry);
    expect(() => applyEvent(entry, event(3, { warningRaised: { warning: { message: "gap" } } }), "run")).toThrow(/event sequence gap/);
    expect(() => applyEvent(entry, event(2, { itemDelta: { turnId: "t", itemId: "i", chunkSeq: "3", text: "b" } }), "run")).toThrow(/chunk sequence gap/);
  });

  it("preserves the paired cursor for same-run resume", () => {
    const old = reset();
    const resumed = acceptWatch(old, { codexId: "c", mode: "WATCH_MODE_RESUMED", headEventSeq: "2", replayFromEventSeq: "1" }, { codexId: "c", afterEventSeq: "0", afterHostRunId: "run" }, "run");
    expect(resumed.view.codex.codexId).toBe("c");
    expect(resumed.cursor).toEqual({ eventSeq: "0", hostRunId: "run" });
  });

  it("tracks the newest workspace access state transition", () => {
    let entry = reset();
    entry = applyEvent(entry, event(1, { workspaceAccessStateUpdated: { accessState: {
      mutationStatus: "WORKSPACE_MUTATION_STATUS_BUSY", activeAgentCount: 2,
      observedAtUnixMs: "10", generation: "4",
    } } }), "run");
    entry = applyEvent(entry, event(2, { workspaceAccessStateUpdated: { accessState: {
      mutationStatus: "WORKSPACE_MUTATION_STATUS_ALLOWED", activeAgentCount: 0,
      quiescenceToken: "epoch-5", observedAtUnixMs: "20", generation: "5",
    } } }), "run");
    expect(entry.view.workspaceAccessState).toMatchObject({
      mutationStatus: "WORKSPACE_MUTATION_STATUS_ALLOWED", generation: "5", quiescenceToken: "epoch-5",
    });
  });
});
