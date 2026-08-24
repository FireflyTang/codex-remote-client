import { HostTransport } from "./transport.js";
import { acceptWatch, applyEvent, clone, handoffRetainedTurn, mergeHistorySnapshots } from "./reducer.js";
import { createLoopbackWebSocketAdapter } from "./loopback-socket.js";

const ACTIVE = new Set([
  "CODEX_STATUS_RUNNING", "CODEX_STATUS_WAITING_FOR_APPROVAL",
  "CODEX_STATUS_WAITING_FOR_USER_INPUT", "CODEX_STATUS_INTERRUPTING",
]);

function randomId(prefix) {
  const id = globalThis.crypto?.randomUUID?.() || `${Date.now()}-${Math.random().toString(16).slice(2)}`;
  return `${prefix}-${id}`;
}

function safeStorage(storage) {
  return {
    get(key) { try { return storage?.getItem(key); } catch { return null; } },
    set(key, value) { try { storage?.setItem(key, value); } catch { /* storage is an enhancement */ } },
  };
}

function isUnmaterializedHistoryError(error) {
  const message = error?.message || "";
  return /not materialized yet/i.test(message)
    && /includeTurns is unavailable before first user message/i.test(message);
}

function initialState(storage) {
  let drafts = {};
  try { drafts = JSON.parse(storage.get("codexRemote.drafts") || "{}"); } catch { /* ignore corrupt local preference */ }
  return {
    connection: { status: "disconnected", url: storage.get("codexRemote.url") || "ws://127.0.0.1:8765/connect", error: null, serverHello: null, hostInfo: null, runtimeInfo: null },
    codexes: [], selectedCodexId: storage.get("codexRemote.selectedCodexId") || "",
    viewsByCodex: {}, historyByCodex: {}, draftsByCodex: drafts, watchByCodex: {}, rpcErrors: [],
  };
}

export function createCodexRemoteController(options = {}) {
  const storage = safeStorage(options.storage === undefined ? globalThis.localStorage : options.storage);
  const socketFactory = options.socketFactory || createLoopbackWebSocketAdapter();
  const now = options.now || Date.now;
  const clientId = storage.get("codexRemote.clientId") || randomId("web");
  storage.set("codexRemote.clientId", clientId);
  const clientRunId = randomId("run");
  let state = initialState(storage);
  let transport = null;
  let wantedUrl = "";
  let manuallyClosed = false;
  let reconnectTimer = null;
  let reconnectAttempt = 0;
  let connectionGeneration = 0;
  let disposed = false;
  const listeners = new Set();
  const entries = new Map();
  const watchFlights = new Map();
  const historyGenerations = new Map();
  let unsubscribeTailnet = null;

  function publish(mutator) {
    const next = clone(state);
    mutator(next);
    state = next;
    for (const listener of listeners) listener(state);
  }

  function updateEntry(codexId, entry) {
    entries.set(codexId, entry);
    publish((next) => {
      next.viewsByCodex[codexId] = clone(entry.view);
      next.watchByCodex[codexId] = {
        status: entry.watched ? "watching" : "idle", lastSeq: entry.cursor?.eventSeq || "0",
        hostRunId: entry.cursor?.hostRunId || "", resetReason: entry.resetReason || "", error: null,
      };
      if (entry.view?.codex) {
        const index = next.codexes.findIndex((codex) => codex.codexId === codexId);
        if (index >= 0) next.codexes[index] = clone(entry.view.codex);
      }
    });
  }

  function onEvent(event, hostRunId) {
    try {
      const entry = applyEvent(entries.get(event.codexId), event, hostRunId);
      updateEntry(event.codexId, entry);
      if (event.turnUpdated && event.turnUpdated.status !== "TURN_STATUS_RUNNING") {
        api.refreshHistory(event.codexId).catch(() => {});
      }
    } catch (error) {
      publish((next) => {
        next.watchByCodex[event?.codexId || "unknown"] = { status: "error", error: error.message };
        next.connection.error = `实时事件无法恢复：${error.message}`;
      });
      transport?.close(error);
    }
  }

  function onClose(instance, error) {
    if (transport !== instance) return;
    transport = null;
    if (manuallyClosed || disposed || !wantedUrl) {
      publish((next) => { next.connection.status = "disconnected"; next.connection.error = error?.message || null; });
      return;
    }
    publish((next) => { next.connection.status = "reconnecting"; next.connection.error = error?.message || "连接中断"; });
    const delay = Math.min(500 * (2 ** reconnectAttempt++), 8000);
    clearTimeout(reconnectTimer);
    reconnectTimer = setTimeout(() => open(wantedUrl).catch(() => {}), delay);
  }

  async function open(url) {
    clearTimeout(reconnectTimer);
    if (transport) transport.close();
    publish((next) => { next.connection.status = reconnectAttempt ? "reconnecting" : "connecting"; next.connection.url = url; next.connection.error = null; });
    const instance = new HostTransport({
      socketFactory, clientId, clientRunId, now,
      onEvent,
      onClose: (error) => onClose(instance, error),
    });
    transport = instance;
    try {
      const hello = await instance.connect(url);
      if (transport !== instance) return;
      reconnectAttempt = 0;
      publish((next) => {
        next.connection.status = "connected"; next.connection.serverHello = clone(hello);
        next.connection.runtimeInfo = clone(hello.runtime); next.connection.error = null;
      });
      connectionGeneration += 1;
      await restore();
    } catch (error) {
      instance.close(error);
      throw error;
    }
  }

  async function restore() {
    const wanted = [...entries.entries()].filter(([, entry]) => entry.watched).map(([id]) => id);
    const host = await api.getHost();
    publish((next) => {
      next.connection.hostInfo = clone(host.host);
      next.connection.runtimeInfo = clone(host.host?.runtime || next.connection.runtimeInfo);
    });
    await api.refreshCodexes();
    const candidates = new Set();
    // Insertion order is the watch-limit priority: the current Codex must not
    // be displaced by stale historical watches, then active/pending work, then
    // the remaining explicit watch intentions.
    if (state.selectedCodexId) candidates.add(state.selectedCodexId);
    for (const codex of state.codexes) if (ACTIVE.has(codex.status)) candidates.add(codex.codexId);
    for (const codexId of wanted) candidates.add(codexId);
    const limit = Number(state.connection.serverHello?.capabilities?.maxWatchesPerConnection || candidates.size);
    for (const id of [...candidates].slice(0, limit)) await api.watchCodex(id);
    if (state.selectedCodexId) await api.refreshHistory(state.selectedCodexId);
  }

  function requireTransport() {
    if (!transport || state.connection.status !== "connected") throw new Error("Host 尚未连接");
    return transport;
  }

  async function rpc(operation, payload, { suppressErrorWhen } = {}) {
    try {
      return await requireTransport().request(operation, payload, randomId(operation));
    } catch (error) {
      if (!suppressErrorWhen?.(error)) {
        publish((next) => {
          next.rpcErrors.push({ operation, message: error.message, detail: clone(error.detail), at: now() });
          next.rpcErrors = next.rpcErrors.slice(-20);
        });
      }
      throw error;
    }
  }

  const api = {
    subscribe(listener) {
      listeners.add(listener);
      return () => listeners.delete(listener);
    },
    getState() { return state; },
    openTailnetLogin() {
      if (!options.tailnet) throw new Error("Tailnet transport is not active");
      options.tailnet.openLogin();
    },
    logoutTailnet() { options.tailnet?.logout(); },
    async connect({ url } = {}) {
      wantedUrl = url || state.connection.url;
      manuallyClosed = false;
      storage.set("codexRemote.url", wantedUrl);
      return open(wantedUrl);
    },
    disconnect() {
      manuallyClosed = true; wantedUrl = ""; clearTimeout(reconnectTimer);
      const old = transport; transport = null; old?.close();
      publish((next) => { next.connection.status = "disconnected"; next.connection.error = null; });
    },
    async selectCodex(codexId) {
      publish((next) => { next.selectedCodexId = codexId; });
      storage.set("codexRemote.selectedCodexId", codexId);
      if (state.connection.status === "connected" && codexId) {
        await api.watchCodex(codexId);
        await api.refreshHistory(codexId);
      }
    },
    getHost() { return rpc("getHost", {}); },
    async refreshCodexes(page = {}) {
      const result = await rpc("listCodexes", { page: { pageSize: page.pageSize || 100, ...(page.pageToken ? { pageToken: page.pageToken } : {}) } });
      publish((next) => {
        next.codexes = clone(result.codexes || []);
        if (!next.selectedCodexId || !next.codexes.some((codex) => codex.codexId === next.selectedCodexId)) next.selectedCodexId = next.codexes[0]?.codexId || "";
      });
      storage.set("codexRemote.selectedCodexId", state.selectedCodexId);
      return result;
    },
    async refreshHistory(codexId, page = {}) {
      const generation = (historyGenerations.get(codexId) || 0) + 1;
      historyGenerations.set(codexId, generation);
      publish((next) => { next.historyByCodex[codexId] = { ...(next.historyByCodex[codexId] || {}), loading: true, error: null }; });
      try {
        const result = await rpc(
          "listHistory",
          { codexId, page: { pageSize: page.pageSize || 100, ...(page.pageToken ? { pageToken: page.pageToken } : {}) } },
          { suppressErrorWhen: (error) => generation !== historyGenerations.get(codexId) || isUnmaterializedHistoryError(error) },
        );
        const history = result.history || { codexId, turns: [] };
        if (generation !== historyGenerations.get(codexId)) return history;
        const mergedHistory = mergeHistorySnapshots(state.historyByCodex[codexId], history);
        const current = entries.get(codexId);
        const handoff = handoffRetainedTurn(current?.view, mergedHistory);
        if (handoff.handedOff) entries.set(codexId, { ...current, view: handoff.view });
        publish((next) => {
          next.historyByCodex[codexId] = { ...clone(handoff.history), loading: false, error: null, nextPageToken: history.page?.nextPageToken || "" };
          if (handoff.handedOff) next.viewsByCodex[codexId] = clone(handoff.view);
        });
        return history;
      } catch (error) {
        if (generation !== historyGenerations.get(codexId)) throw error;
        if (isUnmaterializedHistoryError(error)) {
          const history = {
            ...mergeHistorySnapshots(state.historyByCodex[codexId], { codexId, turns: [], historyComplete: true }),
            loading: false, error: null, nextPageToken: "",
          };
          publish((next) => { next.historyByCodex[codexId] = clone(history); });
          return history;
        }
        publish((next) => { next.historyByCodex[codexId] = { ...(next.historyByCodex[codexId] || {}), loading: false, error: error.message }; });
        throw error;
      }
    },
    watchCodex(codexId) {
      const old = entries.get(codexId);
      if (old?.watched && old.activeGeneration === connectionGeneration) return Promise.resolve(old.view);
      const generation = connectionGeneration;
      const flightKey = `${generation}\0${codexId}`;
      const existing = watchFlights.get(flightKey);
      if (existing) return existing;
      const flight = (async () => {
        const baseline = entries.get(codexId);
        const request = { codexId };
        if (baseline?.cursor?.hostRunId) Object.assign(request, { afterEventSeq: baseline.cursor.eventSeq, afterHostRunId: baseline.cursor.hostRunId });
        publish((next) => { next.watchByCodex[codexId] = { ...(next.watchByCodex[codexId] || {}), status: "watching", error: null }; });
        try {
          const response = await rpc("watchCodex", request);
          if (generation !== connectionGeneration) throw new Error("Watch completed for a superseded connection");
          const entry = acceptWatch(baseline, response, request, state.connection.serverHello.hostRunId);
          entry.activeGeneration = generation;
          updateEntry(codexId, entry);
          return entry.view;
        } catch (error) {
          publish((next) => { next.watchByCodex[codexId] = { ...(next.watchByCodex[codexId] || {}), status: "error", error: error.message }; });
          throw error;
        }
      })();
      watchFlights.set(flightKey, flight);
      flight.finally(() => {
        if (watchFlights.get(flightKey) === flight) watchFlights.delete(flightKey);
      }).catch(() => {});
      return flight;
    },
    async unwatchCodex(codexId) {
      const result = await rpc("unwatchCodex", { codexId });
      const entry = entries.get(codexId);
      if (entry) { entry.watched = false; updateEntry(codexId, entry); }
      return result;
    },
    listDirectories(parentPath = "", page = {}) {
      return rpc("listDirectories", { parentPath, page: { pageSize: page.pageSize || 100, ...(page.pageToken ? { pageToken: page.pageToken } : {}) } });
    },
    listSessionCandidates(cwd, page = {}) {
      return rpc("listSessionCandidates", { cwd, page: { pageSize: page.pageSize || 100, ...(page.pageToken ? { pageToken: page.pageToken } : {}) } });
    },
    async createCodex({ cwd, title = "", createDirectoryIfMissing = false }) {
      const result = await rpc("createCodex", { cwd, title, createDirectoryIfMissing });
      await api.refreshCodexes();
      if (result.codex?.codexId) await api.selectCodex(result.codex.codexId);
      return result;
    },
    async importSession({ sessionId, source }) {
      const result = await rpc("importSession", { sessionId, source });
      await api.refreshCodexes();
      if (result.codex?.codexId) await api.selectCodex(result.codex.codexId);
      return result;
    },
    startTurn(codexId, { prompt, options: turnOptions = {} }) {
      return rpc("startTurn", { codexId, input: [{ text: { text: prompt } }], options: turnOptions });
    },
    interruptTurn(codexId, turnId = "") {
      const active = state.viewsByCodex[codexId]?.activeTurn?.turnId || state.codexes.find((codex) => codex.codexId === codexId)?.activeTurnId;
      return rpc("interruptTurn", { codexId, turnId: turnId || active || "" });
    },
    respondApproval({ codexId, approvalId, decision }) {
      return rpc("respondApproval", { codexId, approvalId, decision });
    },
    respondUserInput({ codexId, userInputRequestId, answers }) {
      return rpc("respondUserInput", { codexId, userInputRequestId, answers });
    },
    setDraft(codexId, text) {
      publish((next) => { next.draftsByCodex[codexId] = text; });
      storage.set("codexRemote.drafts", JSON.stringify(state.draftsByCodex));
    },
    dispose() {
      disposed = true; unsubscribeTailnet?.(); api.disconnect(); listeners.clear();
    },
  };
  if (options.tailnet?.subscribe) {
    publish((next) => {
      next.connection.tailnetState = options.tailnet.state;
      next.connection.loginURL = options.tailnet.loginURL;
    });
    unsubscribeTailnet = options.tailnet.subscribe(({ state: tailnetState, loginURL }) => {
      publish((next) => { next.connection.tailnetState = tailnetState; next.connection.loginURL = loginURL; });
    });
  }
  return api;
}
