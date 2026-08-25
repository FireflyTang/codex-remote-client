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

// ProtoJSON represents bytes as base64. Public workspace APIs accept that
// wire form directly, or a Uint8Array supplied by a browser file picker.
function protoJsonBytes(value) {
  if (typeof value === "string") return value;
  if (!(value instanceof Uint8Array)) throw new TypeError("workspace content must be a base64 string or Uint8Array");
  let binary = "";
  // Avoid a spread call whose argument list is too large for normal uploads.
  for (let offset = 0; offset < value.length; offset += 0x8000) {
    binary += String.fromCharCode(...value.subarray(offset, offset + 0x8000));
  }
  return btoa(binary);
}

function emptyWorkspace() {
  return {
    root: "", accessState: null, directoriesByPath: {}, filesByPath: {}, openFile: null,
    loading: false, error: null, generation: "0", revision: "",
  };
}

function initialState(storage) {
  let drafts = {};
  try { drafts = JSON.parse(storage.get("codexRemote.drafts") || "{}"); } catch { /* ignore corrupt local preference */ }
  return {
    connection: { status: "disconnected", url: storage.get("codexRemote.url") || "ws://127.0.0.1:8765/connect", error: null, serverHello: null, hostInfo: null, runtimeInfo: null },
    codexes: [], selectedCodexId: storage.get("codexRemote.selectedCodexId") || "",
    viewsByCodex: {}, historyByCodex: {}, draftsByCodex: drafts, watchByCodex: {}, workspaceByCodex: {}, rpcErrors: [],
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
  const workspaceRequestGenerations = new Map();
  const openFileGenerationByCodex = new Map();
  const workspaceLoading = new Map();
  const forgottenCodexIds = new Set();
  let codexRefreshGeneration = 0;
  let explicitForegroundCodexIds = [];
  let unsubscribeTailnet = null;

  function publish(mutator) {
    const next = clone(state);
    mutator(next);
    state = next;
    for (const listener of listeners) listener(state);
  }

  function updateEntry(codexId, entry) {
    if (forgottenCodexIds.has(codexId)) return;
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
    // RESET CurrentView is authoritative too: it can be newer than an
    // in-flight GetWorkspace response after a Host restart.
    if (entry.view?.workspaceAccessState) updateWorkspaceAccessState(codexId, entry.view.workspaceAccessState);
  }

  function retireCodexState(codexId) {
    if (!codexId) return;
    forgottenCodexIds.add(codexId);
    entries.delete(codexId);
    for (const key of watchFlights.keys()) if (key.endsWith(`\0${codexId}`)) watchFlights.delete(key);
    historyGenerations.set(codexId, (historyGenerations.get(codexId) || 0) + 1);
    openFileGenerationByCodex.set(codexId, (openFileGenerationByCodex.get(codexId) || 0) + 1);
    workspaceLoading.delete(codexId);
    for (const key of workspaceRequestGenerations.keys()) if (key.startsWith(`${codexId}\0`)) workspaceGeneration(key);
  }

  function removeCodexState(codexId) {
    if (!codexId) return;
    retireCodexState(codexId);
    publish((next) => {
      next.codexes = next.codexes.filter((codex) => codex.codexId !== codexId);
      delete next.viewsByCodex[codexId]; delete next.watchByCodex[codexId];
      delete next.workspaceByCodex[codexId]; delete next.historyByCodex[codexId]; delete next.draftsByCodex[codexId];
      if (next.selectedCodexId === codexId) next.selectedCodexId = next.codexes[0]?.codexId || "";
    });
    storage.set("codexRemote.selectedCodexId", state.selectedCodexId);
    storage.set("codexRemote.drafts", JSON.stringify(state.draftsByCodex));
    syncForegroundCodexIds();
  }

  function getForegroundCodexIds() {
    const ids = state.selectedCodexId ? [state.selectedCodexId, ...explicitForegroundCodexIds] : explicitForegroundCodexIds;
    return [...new Set(ids.filter(Boolean))];
  }

  function syncForegroundCodexIds() {
    transport?.setForegroundCodexIds?.(getForegroundCodexIds());
  }

  function workspaceGeneration(key) {
    const generation = (workspaceRequestGenerations.get(key) || 0) + 1;
    workspaceRequestGenerations.set(key, generation);
    return generation;
  }

  function publishWorkspace(codexId, mutator) {
    publish((next) => {
      const workspace = clone(next.workspaceByCodex[codexId] || emptyWorkspace());
      mutator(workspace);
      next.workspaceByCodex[codexId] = workspace;
    });
  }

  function updateWorkspaceAccessState(codexId, accessState) {
    if (!accessState) return;
    publishWorkspace(codexId, (workspace) => {
      const current = workspace.accessState?.generation || "0";
      if (BigInt(accessState.generation || "0") < BigInt(current)) return;
      workspace.accessState = clone(accessState);
      workspace.generation = accessState.generation || "0";
    });
  }

  function assertWorkspaceResponse(operation, expected, actual) {
    if (actual !== expected) throw new Error(`${operation} response does not match its request`);
  }

  async function workspaceRequest(codexId, requestKey, operation, payload, validate, apply) {
    const key = `${codexId}\0${requestKey}`;
    const generation = workspaceGeneration(key);
    workspaceLoading.set(codexId, (workspaceLoading.get(codexId) || 0) + 1);
    publishWorkspace(codexId, (workspace) => { workspace.loading = true; workspace.error = null; });
    try {
      const result = await rpc(operation, payload, { suppressErrorWhen: () => generation !== workspaceRequestGenerations.get(key) });
      validate(result);
      if (!forgottenCodexIds.has(codexId) && generation === workspaceRequestGenerations.get(key)) {
        publishWorkspace(codexId, (workspace) => apply(workspace, result));
      }
      return result;
    } catch (error) {
      if (generation === workspaceRequestGenerations.get(key)) {
        publishWorkspace(codexId, (workspace) => { workspace.error = error.message; });
      }
      throw error;
    } finally {
      const pending = Math.max(0, (workspaceLoading.get(codexId) || 1) - 1);
      if (pending) workspaceLoading.set(codexId, pending); else workspaceLoading.delete(codexId);
      // Loading is an aggregate across resources. Even a stale request must
      // publish its decrement or a newer request that already completed can
      // leave the workspace spinner stuck forever.
      if (!forgottenCodexIds.has(codexId)) publishWorkspace(codexId, (workspace) => { workspace.loading = pending > 0; });
    }
  }

  function applyWorkspaceEntry(workspace, entry, utf8Text) {
    if (!entry) return;
    workspace.filesByPath ||= {};
    workspace.filesByPath[entry.relativePath] = utf8Text === undefined
      ? { entry: clone(entry) } : { entry: clone(entry), utf8Text };
    for (const directory of Object.values(workspace.directoriesByPath || {})) {
      const index = (directory.entries || []).findIndex((old) => old.relativePath === entry.relativePath);
      if (index >= 0) directory.entries[index] = clone(entry);
    }
  }

  function onEvent(event, hostRunId) {
    try {
      if (event?.codexForgotten) { removeCodexState(event.codexId); return; }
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
      syncForegroundCodexIds();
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
      syncForegroundCodexIds();
      if (state.connection.status === "connected" && codexId) {
        await api.watchCodex(codexId);
        await api.refreshHistory(codexId);
      }
    },
    getHost() { return rpc("getHost", {}); },
    async refreshCodexes(page = {}) {
      const generation = ++codexRefreshGeneration;
      const pageSize = page.pageSize || 100;
      const explicitPage = Boolean(page.pageToken);
      const codexes = [];
      const seenTokens = new Set();
      let pageToken = page.pageToken || "";
      let lastResult = null;
      do {
        if (pageToken && seenTokens.has(pageToken)) throw new Error("ListCodexes returned a repeated page token");
        if (pageToken) seenTokens.add(pageToken);
        lastResult = await rpc("listCodexes", { page: { pageSize, ...(pageToken ? { pageToken } : {}) } }, {
          suppressErrorWhen: () => generation !== codexRefreshGeneration,
        });
        codexes.push(...(lastResult.codexes || []));
        pageToken = lastResult.page?.nextPageToken || "";
      } while (!explicitPage && pageToken);
      if (generation !== codexRefreshGeneration) return { codexes, page: lastResult?.page || {} };
      // An explicit caller page is a partial view, so it must never evict
      // state.  The default path starts from page one and consumes every page.
      if (explicitPage) return { codexes, page: lastResult?.page || {} };
      const authoritativeIds = new Set(codexes.map((codex) => codex.codexId));
      const staleIds = new Set([
        ...entries.keys(), ...Object.keys(state.viewsByCodex), ...Object.keys(state.watchByCodex),
        ...Object.keys(state.workspaceByCodex), ...Object.keys(state.historyByCodex), ...Object.keys(state.draftsByCodex),
      ]);
      for (const codexId of staleIds) if (!authoritativeIds.has(codexId)) retireCodexState(codexId);
      for (const codexId of authoritativeIds) forgottenCodexIds.delete(codexId);
      publish((next) => {
        next.codexes = clone(codexes);
        for (const codexId of staleIds) if (!authoritativeIds.has(codexId)) {
          delete next.viewsByCodex[codexId]; delete next.watchByCodex[codexId];
          delete next.workspaceByCodex[codexId]; delete next.historyByCodex[codexId]; delete next.draftsByCodex[codexId];
        }
        if (!next.selectedCodexId || !next.codexes.some((codex) => codex.codexId === next.selectedCodexId)) next.selectedCodexId = next.codexes[0]?.codexId || "";
      });
      storage.set("codexRemote.selectedCodexId", state.selectedCodexId);
      syncForegroundCodexIds();
      return { codexes, page: lastResult?.page || {} };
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
          if (!forgottenCodexIds.has(codexId)) publish((next) => { next.watchByCodex[codexId] = { ...(next.watchByCodex[codexId] || {}), status: "error", error: error.message }; });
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
    async unmanageCodex(codexId) {
      const result = await rpc("unmanageCodex", { codexId });
      assertWorkspaceResponse("unmanageCodex", codexId, result.codex?.codexId);
      if (result.codex) {
        publish((next) => {
          const index = next.codexes.findIndex((codex) => codex.codexId === codexId);
          if (index >= 0) next.codexes[index] = clone(result.codex);
          if (next.viewsByCodex[codexId]?.codex) next.viewsByCodex[codexId].codex = clone(result.codex);
        });
        const entry = entries.get(codexId);
        if (entry?.view?.codex) { entry.view.codex = clone(result.codex); updateEntry(codexId, entry); }
      }
      return result;
    },
    async renameCodex(codexId, title) {
      const result = await rpc("renameCodex", { codexId, title });
      assertWorkspaceResponse("renameCodex", codexId, result.codex?.codexId);
      assertWorkspaceResponse("renameCodex", title, result.codex?.title);
      if (result.codex) {
        publish((next) => {
          const index = next.codexes.findIndex((codex) => codex.codexId === codexId);
          if (index >= 0) next.codexes[index] = clone(result.codex);
          if (next.viewsByCodex[codexId]?.codex) next.viewsByCodex[codexId].codex = clone(result.codex);
        });
        const entry = entries.get(codexId);
        if (entry?.view?.codex) { entry.view.codex = clone(result.codex); updateEntry(codexId, entry); }
      }
      return result;
    },
    async forgetCodex(codexId) {
      const result = await rpc("forgetCodex", { codexId });
      assertWorkspaceResponse("forgetCodex", codexId, result.codexId);
      removeCodexState(codexId);
      return result;
    },
    getWorkspace(codexId) {
      return workspaceRequest(codexId, "access", "getWorkspace", { codexId }, (result) => assertWorkspaceResponse("getWorkspace", codexId, result.codexId), (workspace, result) => {
        workspace.root = result.workspaceRoot || "";
        if (result.accessState) {
          if (BigInt(result.accessState.generation || "0") >= BigInt(workspace.accessState?.generation || "0")) {
            workspace.accessState = clone(result.accessState);
            workspace.generation = result.accessState.generation || "0";
          }
        }
      });
    },
    listWorkspaceEntries(codexId, relativeDirectory = "", page = {}) {
      return workspaceRequest(codexId, `directory:${relativeDirectory}`, "listWorkspaceEntries", {
        codexId, relativeDirectory,
        page: { pageSize: page.pageSize || 100, ...(page.pageToken ? { pageToken: page.pageToken } : {}) },
      }, (result) => {
        assertWorkspaceResponse("listWorkspaceEntries", codexId, result.codexId);
        if (result.relativeDirectory === undefined && relativeDirectory === "") result.relativeDirectory = "";
        assertWorkspaceResponse("listWorkspaceEntries", relativeDirectory, result.relativeDirectory);
      }, (workspace, result) => {
        workspace.directoriesByPath[result.relativeDirectory ?? relativeDirectory] = {
          entries: clone(result.entries || []), page: clone(result.page || {}),
        };
      });
    },
    readWorkspaceTextFile(codexId, relativePath) {
      const openGeneration = (openFileGenerationByCodex.get(codexId) || 0) + 1;
      openFileGenerationByCodex.set(codexId, openGeneration);
      return workspaceRequest(codexId, `file:${relativePath}`, "readWorkspaceTextFile", { codexId, relativePath }, (result) => assertWorkspaceResponse("readWorkspaceTextFile", relativePath, result.entry?.relativePath), (workspace, result) => {
        applyWorkspaceEntry(workspace, result.entry, result.utf8Text || "");
        if (openGeneration !== openFileGenerationByCodex.get(codexId)) return;
        workspace.openFile = { entry: clone(result.entry), utf8Text: result.utf8Text || "" };
        workspace.revision = result.entry?.revision || "";
      });
    },
    writeWorkspaceTextFile({ codexId, relativePath, utf8Text, expectedRevision = "", expectedQuiescenceToken, condition }) {
      return workspaceRequest(codexId, `write:${relativePath}`, "writeWorkspaceTextFile", {
        codexId, relativePath, utf8Text, expectedRevision, condition,
        ...(expectedQuiescenceToken === undefined ? {} : { expectedQuiescenceToken }),
      }, (result) => assertWorkspaceResponse("writeWorkspaceTextFile", relativePath, result.entry?.relativePath), (workspace, result) => {
        applyWorkspaceEntry(workspace, result.entry, utf8Text);
        workspace.revision = result.entry?.revision || workspace.revision;
        if (workspace.openFile?.entry?.relativePath === result.entry?.relativePath) workspace.openFile = { entry: clone(result.entry), utf8Text };
      });
    },
    uploadWorkspaceEntry({ codexId, destinationPath, kind, content, expectedQuiescenceToken }) {
      return workspaceRequest(codexId, `upload:${destinationPath}`, "uploadWorkspaceEntry", {
        codexId, destinationPath, kind, content: protoJsonBytes(content), expectedQuiescenceToken,
      }, (result) => assertWorkspaceResponse("uploadWorkspaceEntry", destinationPath, result.entry?.relativePath), (workspace, result) => { applyWorkspaceEntry(workspace, result.entry); workspace.revision = result.entry?.revision || workspace.revision; });
    },
    downloadWorkspaceEntry(codexId, relativePath) {
      return workspaceRequest(codexId, `download:${relativePath}`, "downloadWorkspaceEntry", { codexId, relativePath }, (result) => assertWorkspaceResponse("downloadWorkspaceEntry", relativePath, result.entry?.relativePath), (workspace, result) => {
        applyWorkspaceEntry(workspace, result.entry);
      });
    },
    getForegroundCodexIds,
    setForegroundCodexIds(codexIds) {
      explicitForegroundCodexIds = [...new Set((codexIds || []).filter((id) => typeof id === "string" && id))];
      syncForegroundCodexIds();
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
