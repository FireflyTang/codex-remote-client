import { eventPayload } from "../protocol/frame.js";

export function clone(value) {
  if (value === undefined) return undefined;
  return typeof structuredClone === "function" ? structuredClone(value) : JSON.parse(JSON.stringify(value));
}

function seq(value) {
  try { return BigInt(value || "0"); } catch { throw new Error(`invalid event sequence ${value}`); }
}

function mergeCompleteness(left, right) {
  if (!left) return clone(right);
  if (!right) return clone(left);
  const reasons = [left.reason, right.reason].filter(Boolean);
  return {
    ...left,
    truncated: Boolean(left.truncated || right.truncated),
    incomplete: Boolean(left.incomplete || right.incomplete),
    originalSizeBytes: seq(left.originalSizeBytes) >= seq(right.originalSizeBytes)
      ? left.originalSizeBytes : right.originalSizeBytes,
    reason: [...new Set(reasons)].join("; "),
  };
}

function ensureTurn(view, turnId) {
  if (!view.activeTurn || view.activeTurn.turnId !== turnId) {
    view.activeTurn = { turnId, status: "TURN_STATUS_RUNNING", items: [] };
  }
  view.activeTurn.items ||= [];
  return view.activeTurn;
}

function turnId(turn) {
  return turn?.turnId || turn?.turn_id || "";
}

function isRunningTurn(turn) {
  return turn?.status === "TURN_STATUS_RUNNING" || turn?.status === "running";
}

const MONOTONIC_TEXT_FIELDS = new Set([
  "text", "output", "unifiedDiff", "unified_diff", "resultSummary", "result_summary", "summary",
]);
const TERMINAL_TURN_STATUSES = new Set([
  "TURN_STATUS_COMPLETED", "TURN_STATUS_FAILED", "TURN_STATUS_INTERRUPTED",
]);
const TERMINAL_ITEM_STATUSES = new Set([
  "ITEM_STATUS_COMPLETED", "ITEM_STATUS_FAILED", "ITEM_STATUS_CANCELLED",
]);

function mergeStatus(left, right, terminalStatuses) {
  if (!right || right.endsWith("_UNSPECIFIED")) return left;
  if (terminalStatuses.has(left) && !terminalStatuses.has(right)) return left;
  return right;
}

function mergeValue(left, right, key = "") {
  if (right === undefined || right === null) return clone(left);
  if (left === undefined || left === null) return clone(right);
  if (typeof left === "string" && typeof right === "string") {
    if (MONOTONIC_TEXT_FIELDS.has(key)) return right.length >= left.length ? right : left;
    return right || left;
  }
  if (Array.isArray(left) && Array.isArray(right)) return clone(right.length ? right : left);
  if (typeof left === "object" && typeof right === "object" && !Array.isArray(left) && !Array.isArray(right)) {
    const out = clone(left);
    for (const [childKey, value] of Object.entries(right)) out[childKey] = mergeValue(left[childKey], value, childKey);
    return out;
  }
  return clone(right);
}

function itemId(item) {
  return item?.itemId || item?.item_id || "";
}

function mergeItemSnapshots(left, right) {
  const merged = mergeValue(left, right);
  merged.status = mergeStatus(left?.status, right?.status, TERMINAL_ITEM_STATUSES);
  return merged;
}

export function mergeTurnSnapshots(left, right) {
  if (!left) return clone(right);
  if (!right) return clone(left);
  const merged = mergeValue(left, right);
  merged.status = mergeStatus(left.status, right.status, TERMINAL_TURN_STATUSES);
  const rightById = new Map((right.items || []).map((item) => [itemId(item), item]));
  const seen = new Set();
  merged.items = (left.items || []).map((item) => {
    const id = itemId(item);
    if (id) seen.add(id);
    return id && rightById.has(id) ? mergeItemSnapshots(item, rightById.get(id)) : clone(item);
  });
  for (const item of right.items || []) {
    const id = itemId(item);
    if (!id || !seen.has(id)) {
      merged.items.push(clone(item));
      if (id) seen.add(id);
    }
  }
  merged.completeness = mergeCompleteness(left.completeness, right.completeness);
  return merged;
}

export function mergeHistorySnapshots(left, right) {
  if (!left) return clone(right);
  if (!right) return clone(left);
  const merged = mergeValue(left, right);
  const rightById = new Map((right.turns || []).map((turn) => [turnId(turn), turn]));
  const seen = new Set();
  merged.turns = (left.turns || []).map((turn) => {
    const id = turnId(turn);
    if (id) seen.add(id);
    return id && rightById.has(id) ? mergeTurnSnapshots(turn, rightById.get(id)) : clone(turn);
  });
  for (const turn of right.turns || []) {
    const id = turnId(turn);
    if (!id || !seen.has(id)) {
      merged.turns.push(clone(turn));
      if (id) seen.add(id);
    }
  }
  merged.completeness = mergeCompleteness(left.completeness, right.completeness);
  return merged;
}

export function handoffRetainedTurn(view, history) {
  const retained = view?.activeTurn || view?.active_turn;
  const retainedId = turnId(retained);
  if (!retainedId || isRunningTurn(retained)) return { view, history, handedOff: false };
  const index = (history?.turns || []).findIndex((turn) => turnId(turn) === retainedId);
  if (index < 0) return { view, history, handedOff: false };
  const enrichedHistory = clone(history);
  enrichedHistory.turns[index] = mergeTurnSnapshots(retained, history.turns[index]);
  const next = clone(view);
  delete next.activeTurn;
  delete next.active_turn;
  return { view: next, history: enrichedHistory, handedOff: true };
}

function findItem(turn, itemId) {
  return turn.items.find((item) => item.itemId === itemId);
}

function upsertItem(turn, item) {
  const index = turn.items.findIndex((old) => old.itemId === item.itemId);
  if (index < 0) turn.items.push(clone(item));
  else turn.items[index] = mergeItemSnapshots(turn.items[index], item);
}

function pendingIdentity(pending) {
  if (pending?.approval) return [pending.approval.approvalId, pending.approval.status !== "APPROVAL_STATUS_PENDING"];
  if (pending?.userInput) return [pending.userInput.userInputRequestId, Boolean(pending.userInput.resolved)];
  return ["", false];
}

function recalculateStatus(view) {
  if (!view.codex) return;
  if (view.pendingRequests.some((request) => request.approval)) view.codex.status = "CODEX_STATUS_WAITING_FOR_APPROVAL";
  else if (view.pendingRequests.some((request) => request.userInput)) view.codex.status = "CODEX_STATUS_WAITING_FOR_USER_INPUT";
  else if (isRunningTurn(view.activeTurn || view.active_turn)) view.codex.status = "CODEX_STATUS_RUNNING";
  else if ((view.activeTurn || view.active_turn)?.status === "TURN_STATUS_FAILED") view.codex.status = "CODEX_STATUS_ERROR";
  else view.codex.status = "CODEX_STATUS_IDLE";
}

function appendDelta(item, delta) {
  if (Object.hasOwn(delta, "text")) {
    const target = ["agentMessage", "reasoningSummary", "command", "fileChange"].find((key) => item[key]);
    const field = target === "fileChange" ? "unifiedDiff" : target === "command" ? "output" : "text";
    if (!target) throw new Error(`text delta does not match item ${item.itemId}`);
    item[target][field] = (item[target][field] || "") + delta.text;
  } else if (delta.commandOutput) {
    if (!item.command) throw new Error(`command delta does not match item ${item.itemId}`);
    item.command.output = (item.command.output || "") + (delta.commandOutput.text || "");
  } else {
    throw new Error("unsupported item delta");
  }
}

export function acceptWatch(previous, response, request, hostRunId) {
  if (!response?.codexId || response.codexId !== request?.codexId || !hostRunId) throw new Error("incomplete watch response");
  const hadSeq = Object.hasOwn(request, "afterEventSeq");
  if (hadSeq !== Boolean(request.afterHostRunId)) throw new Error("watch cursor is not paired");
  if (response.mode === "WATCH_MODE_RESET") {
    if (!response.resetView?.codex || response.resetView.codex.codexId !== response.codexId) throw new Error("RESET has no matching CurrentView");
    if (seq(response.resetView.headEventSeq) !== seq(response.headEventSeq)) throw new Error("RESET head sequence mismatch");
    if (!response.resetReason || response.resetReason === "WATCH_RESET_REASON_UNSPECIFIED") throw new Error("RESET has no reason");
    return {
      view: clone(response.resetView),
      cursor: { eventSeq: response.headEventSeq || "0", hostRunId },
      watched: true,
      chunks: inferChunks(response.resetView),
      cursorOnly: false,
      resetReason: response.resetReason,
    };
  }
  if (response.mode !== "WATCH_MODE_RESUMED" || !hadSeq || request.afterHostRunId !== hostRunId) throw new Error("invalid RESUMED watch response");
  if (seq(response.headEventSeq) < seq(request.afterEventSeq) || seq(response.replayFromEventSeq) !== seq(request.afterEventSeq) + 1n) {
    throw new Error("invalid RESUMED replay range");
  }
  const matches = previous?.view && previous.cursor?.hostRunId === hostRunId && seq(previous.cursor.eventSeq) === seq(request.afterEventSeq);
  return {
    view: matches ? clone(previous.view) : {
      codex: { codexId: response.codexId }, headEventSeq: request.afterEventSeq,
      completeness: { incomplete: true, reason: "watch resumed without RESET baseline; state contains only replayed activity" },
    },
    cursor: { eventSeq: request.afterEventSeq, hostRunId },
    watched: true,
    chunks: matches ? new Map(previous.chunks) : new Map(),
    cursorOnly: !matches,
    resetReason: "",
  };
}

function inferChunks(view) {
  const chunks = new Map();
  for (const item of view?.activeTurn?.items || []) chunks.set(`${view.activeTurn.turnId}\0${item.itemId}`, { unknown: true, last: 0n });
  return chunks;
}

export function applyEvent(entry, rawEvent, hostRunId) {
  if (!entry?.watched || !rawEvent?.codexId || !rawEvent.eventSeq || entry.cursor.hostRunId !== hostRunId) throw new Error("event for unwatched Codex or unexpected Host run");
  const next = seq(rawEvent.eventSeq);
  const current = seq(entry.cursor.eventSeq);
  if (next <= current) return entry;
  if (next !== current + 1n) throw new Error(`event sequence gap: got ${next} after ${current}`);
  const out = { ...entry, view: clone(entry.view), chunks: new Map(entry.chunks) };
  const view = out.view;
  view.pendingRequests ||= [];
  const kind = eventPayload(rawEvent);
  if (kind === "codexUpdated") {
    if (!rawEvent.codexUpdated?.codex) throw new Error("empty Codex update");
    view.codex = clone(rawEvent.codexUpdated.codex);
  } else if (kind === "turnUpdated") {
    const update = rawEvent.turnUpdated;
    if (!update?.turnId) throw new Error("empty turn update");
    if (update.status === "TURN_STATUS_RUNNING") {
      const turn = ensureTurn(view, update.turnId);
      Object.assign(turn, clone(update));
      view.codex ||= { codexId: rawEvent.codexId };
      view.codex.status = "CODEX_STATUS_RUNNING";
      view.codex.activeTurnId = update.turnId;
    } else {
      // Keep the just-finished live snapshot visible until ListHistory has
      // materialized this exact turn. The controller swaps the two sources in
      // one state publication, so the UI never observes an empty frame.
      const turn = ensureTurn(view, update.turnId);
      Object.assign(turn, clone(update));
      view.codex ||= { codexId: rawEvent.codexId };
      view.codex.status = update.status === "TURN_STATUS_FAILED" ? "CODEX_STATUS_ERROR" : "CODEX_STATUS_IDLE";
      view.codex.activeTurnId = "";
    }
  } else if (["itemStarted", "itemUpdated", "itemCompleted"].includes(kind)) {
    const item = rawEvent[kind]?.item;
    if (!item?.itemId || !item.turnId) throw new Error("incomplete item event");
    const turn = ensureTurn(view, item.turnId);
    upsertItem(turn, item);
    if (kind === "itemStarted") out.chunks.set(`${item.turnId}\0${item.itemId}`, { last: 0n, unknown: false });
    turn.completeness = mergeCompleteness(turn.completeness, item.completeness);
    view.completeness = mergeCompleteness(view.completeness, item.completeness);
  } else if (kind === "itemDelta") {
    const delta = rawEvent.itemDelta;
    if (!delta?.turnId || !delta.itemId || !delta.chunkSeq) throw new Error("incomplete item delta");
    const key = `${delta.turnId}\0${delta.itemId}`;
    const chunk = out.chunks.get(key);
    const chunkSeq = seq(delta.chunkSeq);
    if (chunk && !chunk.unknown && chunkSeq <= chunk.last) return entry;
    if (!chunk && !out.cursorOnly && chunkSeq !== 1n) throw new Error(`item chunk sequence gap at ${chunkSeq}`);
    if (chunk && !chunk.unknown && chunkSeq !== chunk.last + 1n) throw new Error(`item chunk sequence gap at ${chunkSeq}`);
    const turn = ensureTurn(view, delta.turnId);
    let item = findItem(turn, delta.itemId);
    if (!item) {
      item = { itemId: delta.itemId, turnId: delta.turnId, status: "ITEM_STATUS_RUNNING" };
      if (delta.commandOutput) item.command = {};
      else item.agentMessage = {};
      turn.items.push(item);
    }
    appendDelta(item, delta);
    out.chunks.set(key, { last: chunkSeq, unknown: false });
    item.completeness = mergeCompleteness(item.completeness, rawEvent.completeness);
    turn.completeness = mergeCompleteness(turn.completeness, rawEvent.completeness);
  } else if (kind === "pendingRequestUpdated") {
    const pending = rawEvent.pendingRequestUpdated?.request;
    const [id, resolved] = pendingIdentity(pending);
    if (!id) throw new Error("empty pending request");
    const index = view.pendingRequests.findIndex((old) => pendingIdentity(old)[0] === id);
    if (resolved && index >= 0) view.pendingRequests.splice(index, 1);
    else if (!resolved && index >= 0) view.pendingRequests[index] = clone(pending);
    else if (!resolved) view.pendingRequests.push(clone(pending));
    recalculateStatus(view);
  } else if (kind === "warningRaised") {
    if (!rawEvent.warningRaised?.warning) throw new Error("empty warning");
    view.codex ||= { codexId: rawEvent.codexId };
    view.codex.warnings ||= [];
    view.codex.warnings.push(clone(rawEvent.warningRaised.warning));
  } else if (kind === "workspaceAccessStateUpdated") {
    const accessState = rawEvent.workspaceAccessStateUpdated?.accessState;
    if (!accessState) throw new Error("empty workspace access state update");
    // Access generations are monotonic independently of the event sequence.
    // Keep the newest state should a Host ever replay a duplicate transition.
    if (!view.workspaceAccessState || seq(accessState.generation) >= seq(view.workspaceAccessState.generation)) {
      view.workspaceAccessState = clone(accessState);
    }
  } else throw new Error("unsupported event payload");
  out.cursor = { eventSeq: rawEvent.eventSeq, hostRunId };
  view.headEventSeq = rawEvent.eventSeq;
  view.generatedAtUnixMs = rawEvent.occurredAtUnixMs;
  view.completeness = mergeCompleteness(view.completeness, rawEvent.completeness);
  return out;
}
