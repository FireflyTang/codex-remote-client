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

function findItem(turn, itemId) {
  return turn.items.find((item) => item.itemId === itemId);
}

function upsertItem(turn, item) {
  const index = turn.items.findIndex((old) => old.itemId === item.itemId);
  if (index < 0) turn.items.push(clone(item));
  else turn.items[index] = clone(item);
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
  else if (view.activeTurn) view.codex.status = "CODEX_STATUS_RUNNING";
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
      view.activeTurn = undefined;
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
  } else throw new Error("unsupported event payload");
  out.cursor = { eventSeq: rawEvent.eventSeq, hostRunId };
  view.headEventSeq = rawEvent.eventSeq;
  view.generatedAtUnixMs = rawEvent.occurredAtUnixMs;
  view.completeness = mergeCompleteness(view.completeness, rawEvent.completeness);
  return out;
}
