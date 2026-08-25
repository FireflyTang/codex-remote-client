import { afterEach, describe, expect, it, vi } from "vitest";
import { createCodexRemoteController } from "./controller.js";

const serverHello = {
  serverHello: {
    connectionId: "connection", hostId: "host", hostRunId: "same-run",
    protocolVersion: { major: 1, minor: 1, patch: 2 }, hostVersion: "demo", hostStatus: "HOST_STATUS_READY",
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
    this.lastRequest = request;
    const operation = Object.keys(request).find((key) => !["requestId", "sentAtUnixMs", "deadlineUnixMs"].includes(key));
    if (operation === "getWorkspace" && this.workspaceError) {
      this.emit("message", { data: JSON.stringify({ response: { requestId: request.requestId, respondedAtUnixMs: "1", error: this.workspaceError } }) });
      return;
    }
    let result;
    if (operation === "getHost") result = { host: { hostId: "host", status: "HOST_STATUS_READY", runtime: { status: "RUNTIME_STATUS_READY" } }, capabilities: {} };
    else if (operation === "listCodexes") {
      this.listCodexRequests ||= [];
      this.listCodexRequests.push(request.listCodexes);
      result = this.codexPages?.[request.listCodexes.page?.pageToken || ""]
        || { codexes: this.codexes || [{ codexId: "c", status: "CODEX_STATUS_RUNNING" }], page: {} };
    }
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
        : { codexId: "c", mode: "WATCH_MODE_RESET", headEventSeq: "7", resetReason: "WATCH_RESET_REASON_INITIAL_WATCH", resetView: { codex: { codexId: "c", status: "CODEX_STATUS_RUNNING" }, headEventSeq: "7", pendingRequests: [], ...(this.resetAccessState ? { workspaceAccessState: this.resetAccessState } : {}) } };
      if (this.delayWatch) {
        this.releaseWatch = () => this.emit("message", { data: JSON.stringify({ response: { requestId: request.requestId, respondedAtUnixMs: "1", [operation]: result } }) });
        return;
      }
    } else if (operation === "getWorkspace") result = { codexId: request.getWorkspace.codexId, workspaceRoot: "/work/c", accessState: { mutationStatus: "WORKSPACE_MUTATION_STATUS_ALLOWED", activeAgentCount: 0, quiescenceToken: "q", observedAtUnixMs: "1", generation: "1" } };
    else if (operation === "listWorkspaceEntries") {
      result = { codexId: request.listWorkspaceEntries.codexId, relativeDirectory: request.listWorkspaceEntries.relativeDirectory, entries: [{ relativePath: "note.txt", name: "note.txt", kind: "WORKSPACE_ENTRY_KIND_REGULAR_FILE", sizeBytes: "2", modifiedAtUnixMs: "1", revision: "r1", textViewable: true, textEditable: true }], page: {} };
      if (this.omitRootRelativeDirectory && result.relativeDirectory === "") delete result.relativeDirectory;
    }
    else if (operation === "readWorkspaceTextFile") result = { entry: { relativePath: request.readWorkspaceTextFile.relativePath, name: "note.txt", kind: "WORKSPACE_ENTRY_KIND_REGULAR_FILE", sizeBytes: "2", modifiedAtUnixMs: "1", revision: "r1", textViewable: true, textEditable: true }, utf8Text: "ok" };
    else if (operation === "writeWorkspaceTextFile") result = { entry: { relativePath: request.writeWorkspaceTextFile.relativePath, name: "note.txt", kind: "WORKSPACE_ENTRY_KIND_REGULAR_FILE", sizeBytes: "2", modifiedAtUnixMs: "1", revision: "r2", textViewable: true, textEditable: true }, deduplicated: false };
    else if (operation === "uploadWorkspaceEntry") result = { entry: { relativePath: request.uploadWorkspaceEntry.destinationPath, name: "file.bin", kind: "WORKSPACE_ENTRY_KIND_REGULAR_FILE", sizeBytes: "2", modifiedAtUnixMs: "1", revision: "r2" }, deduplicated: false };
    else if (operation === "downloadWorkspaceEntry") result = { entry: { relativePath: request.downloadWorkspaceEntry.relativePath, name: "file.bin", kind: "WORKSPACE_ENTRY_KIND_REGULAR_FILE", sizeBytes: "2", modifiedAtUnixMs: "1", revision: "r2" }, kind: "WORKSPACE_DOWNLOAD_KIND_REGULAR_FILE", filename: "file.bin", content: "AQI=" };
    else if (operation === "unmanageCodex") result = { codex: { codexId: request.unmanageCodex.codexId, status: "CODEX_STATUS_IDLE", managementState: "MANAGEMENT_STATE_UNMANAGED", managedUntilUnixMs: "0" }, deduplicated: false };
    else if (operation === "renameCodex") result = { codex: { codexId: request.renameCodex.codexId, title: request.renameCodex.title } };
    else if (operation === "forgetCodex") result = { codexId: request.forgetCodex.codexId, deduplicated: false };
    else throw new Error(`unexpected operation ${operation}`);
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

  it("treats ListCodexes as authoritative and evicts absent local state", async () => {
    const socket = new HostSocket([]);
    const controller = createCodexRemoteController({ storage: null, socketFactory: () => socket });
    await controller.connect({ url: "ws://127.0.0.1/connect" });
    controller.setDraft("c", "draft");
    await controller.getWorkspace("c");
    socket.codexes = [];
    await controller.refreshCodexes();
    const state = controller.getState();
    expect(state.selectedCodexId).toBe("");
    expect(state.codexes).toEqual([]);
    for (const keyed of [state.viewsByCodex, state.watchByCodex, state.workspaceByCodex, state.historyByCodex, state.draftsByCodex]) expect(keyed.c).toBeUndefined();
    controller.dispose();
  });

  it("collects every ListCodexes page before authoritative reconciliation", async () => {
    const socket = new HostSocket([]);
    const firstPage = [{ codexId: "c", status: "CODEX_STATUS_IDLE" }, ...Array.from({ length: 99 }, (_, index) => ({ codexId: `c-${index + 1}`, status: "CODEX_STATUS_IDLE" }))];
    socket.codexPages = {
      "": { codexes: firstPage, page: { nextPageToken: "page-2" } },
      "page-2": { codexes: [{ codexId: "c-100", status: "CODEX_STATUS_IDLE" }], page: {} },
    };
    const controller = createCodexRemoteController({ storage: null, socketFactory: () => socket });
    await controller.connect({ url: "ws://127.0.0.1/connect" });
    expect(socket.listCodexRequests.map((request) => request.page.pageToken || "")).toEqual(["", "page-2"]);
    expect(controller.getState().codexes).toHaveLength(101);
    expect(controller.getState().codexes.at(-1)).toMatchObject({ codexId: "c-100" });
    controller.dispose();
  });

  it("rejects a cyclic ListCodexes page token before reconciliation", async () => {
    const socket = new HostSocket([]);
    const controller = createCodexRemoteController({ storage: null, socketFactory: () => socket });
    await controller.connect({ url: "ws://127.0.0.1/connect" });
    socket.codexPages = {
      "": { codexes: [{ codexId: "new", status: "CODEX_STATUS_IDLE" }], page: { nextPageToken: "loop" } },
      loop: { codexes: [{ codexId: "other", status: "CODEX_STATUS_IDLE" }], page: { nextPageToken: "loop" } },
    };
    await expect(controller.refreshCodexes()).rejects.toThrow(/repeated page token/);
    expect(controller.getState().codexes).toMatchObject([{ codexId: "c" }]);
    controller.dispose();
  });

  it("keeps a newer concurrent Codex refresh when an older page returns late", async () => {
    const socket = new HostSocket([]);
    const controller = createCodexRemoteController({ storage: null, socketFactory: () => socket });
    await controller.connect({ url: "ws://127.0.0.1/connect" });
    const send = socket.send.bind(socket);
    const requests = [];
    socket.send = (raw) => {
      const frame = JSON.parse(raw);
      if (frame.request?.listCodexes) { requests.push(frame.request); return; }
      send(raw);
    };
    const oldRefresh = controller.refreshCodexes();
    const newRefresh = controller.refreshCodexes();
    for (let index = 0; index < 20 && requests.length < 2; index += 1) await Promise.resolve();
    const reply = (request, codexId) => socket.emit("message", { data: JSON.stringify({ response: {
      requestId: request.requestId, respondedAtUnixMs: "1", listCodexes: { codexes: [{ codexId, status: "CODEX_STATUS_IDLE" }], page: {} },
    } }) });
    reply(requests[1], "new");
    await newRefresh;
    reply(requests[0], "old");
    await oldRefresh;
    expect(controller.getState().codexes).toEqual([{ codexId: "new", status: "CODEX_STATUS_IDLE" }]);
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

  it("caches workspace snapshots and normalizes binary uploads to ProtoJSON base64", async () => {
    const socket = new HostSocket([]);
    const controller = createCodexRemoteController({ storage: null, socketFactory: () => socket });
    await controller.connect({ url: "ws://127.0.0.1/connect" });
    const workspace = controller.getWorkspace("c");
    expect(workspace).toBeInstanceOf(Promise);
    const listing = controller.listWorkspaceEntries("c");
    await expect(workspace).resolves.toMatchObject({ workspaceRoot: "/work/c" });
    await listing;
    await controller.readWorkspaceTextFile("c", "note.txt");
    const uploaded = await controller.uploadWorkspaceEntry({
      codexId: "c", destinationPath: "file.bin", kind: "WORKSPACE_UPLOAD_KIND_REGULAR_FILE",
      content: new Uint8Array([1, 2]), condition: "WORKSPACE_WRITE_CONDITION_UPSERT", expectedQuiescenceToken: "q",
    });
    expect(uploaded.entry.revision).toBe("r2");
    expect(socket.lastRequest.uploadWorkspaceEntry.content).toBe("AQI=");
    expect(Object.keys(socket.lastRequest.uploadWorkspaceEntry).sort()).toEqual([
      "codexId", "content", "destinationPath", "expectedQuiescenceToken", "kind",
    ]);
    expect(controller.getState().workspaceByCodex.c).toMatchObject({
      root: "/work/c", generation: "1", revision: "r2",
      directoriesByPath: { "": { entries: [{ relativePath: "note.txt" }] } },
      openFile: { utf8Text: "ok", entry: { revision: "r1" } }, loading: false, error: null,
    });
    controller.dispose();
  });

  it("accepts a ProtoJSON root workspace listing with relativeDirectory omitted", async () => {
    const socket = new HostSocket([]);
    socket.omitRootRelativeDirectory = true;
    const controller = createCodexRemoteController({ storage: null, socketFactory: () => socket });
    await controller.connect({ url: "ws://127.0.0.1/connect" });
    const result = await controller.listWorkspaceEntries("c", "");
    expect(Object.hasOwn(result, "relativeDirectory")).toBe(true);
    expect(result.relativeDirectory).toBe("");
    expect(controller.getState().workspaceByCodex.c.directoriesByPath[""]?.entries).toHaveLength(1);
    controller.dispose();
  });

  it("keeps an unrelated file read while a directory listing completes", async () => {
    const socket = new HostSocket([]);
    const send = socket.send.bind(socket);
    socket.send = (raw) => {
      const frame = JSON.parse(raw);
      if (frame.request?.readWorkspaceTextFile) { socket.delayedRead = frame.request; return; }
      send(raw);
    };
    const controller = createCodexRemoteController({ storage: null, socketFactory: () => socket });
    await controller.connect({ url: "ws://127.0.0.1/connect" });
    const read = controller.readWorkspaceTextFile("c", "old.txt");
    await controller.listWorkspaceEntries("c");
    socket.emit("message", { data: JSON.stringify({ response: {
      requestId: socket.delayedRead.requestId, respondedAtUnixMs: "1",
      readWorkspaceTextFile: { entry: { relativePath: "old.txt", name: "old.txt", kind: "WORKSPACE_ENTRY_KIND_REGULAR_FILE", sizeBytes: "1", modifiedAtUnixMs: "1", revision: "old" }, utf8Text: "old" },
    } }) });
    await read;
    expect(controller.getState().workspaceByCodex.c.openFile).toMatchObject({ entry: { relativePath: "old.txt" }, utf8Text: "old" });
    expect(controller.getState().workspaceByCodex.c.directoriesByPath[""]?.entries).toHaveLength(1);
    controller.dispose();
  });

  it("keeps the newest same-directory result and clears aggregate loading after reverse completion", async () => {
    const socket = new HostSocket([]);
    const send = socket.send.bind(socket);
    socket.delayedLists = [];
    socket.send = (raw) => {
      const frame = JSON.parse(raw);
      if (frame.request?.listWorkspaceEntries) { socket.delayedLists.push(frame.request); return; }
      send(raw);
    };
    const controller = createCodexRemoteController({ storage: null, socketFactory: () => socket });
    await controller.connect({ url: "ws://127.0.0.1/connect" });
    const first = controller.listWorkspaceEntries("c", "src");
    const second = controller.listWorkspaceEntries("c", "src");
    expect(controller.getState().workspaceByCodex.c.loading).toBe(true);
    const reply = (request, name) => socket.emit("message", { data: JSON.stringify({ response: { requestId: request.requestId, respondedAtUnixMs: "1", listWorkspaceEntries: {
      codexId: "c", relativeDirectory: "src", entries: [{ relativePath: `src/${name}`, name, kind: "WORKSPACE_ENTRY_KIND_REGULAR_FILE", sizeBytes: "1", modifiedAtUnixMs: "1", revision: name }], page: {},
    } } }) });
    reply(socket.delayedLists[1], "new.txt");
    await second;
    reply(socket.delayedLists[0], "old.txt");
    await first;
    expect(controller.getState().workspaceByCodex.c).toMatchObject({
      directoriesByPath: { src: { entries: [{ relativePath: "src/new.txt" }] } }, loading: false,
    });
    controller.dispose();
  });

  it("returns workspace RPC rejection to the UI caller", async () => {
    const socket = new HostSocket([]);
    socket.workspaceError = { code: "ERROR_CODE_INVALID_REQUEST", message: "workspace unavailable" };
    const controller = createCodexRemoteController({ storage: null, socketFactory: () => socket });
    await controller.connect({ url: "ws://127.0.0.1/connect" });
    await expect(controller.getWorkspace("c")).rejects.toThrow("workspace unavailable");
    expect(controller.getState().workspaceByCodex.c.error).toBe("workspace unavailable");
    controller.dispose();
  });

  it("rejects cross-Codex and cross-path workspace responses without applying them", async () => {
    const socket = new HostSocket([]);
    const send = socket.send.bind(socket);
    socket.send = (raw) => {
      const frame = JSON.parse(raw);
      if (frame.request?.getWorkspace || frame.request?.readWorkspaceTextFile) { socket.mismatchRequest = frame.request; return; }
      send(raw);
    };
    const controller = createCodexRemoteController({ storage: null, socketFactory: () => socket });
    await controller.connect({ url: "ws://127.0.0.1/connect" });
    const get = controller.getWorkspace("c");
    socket.emit("message", { data: JSON.stringify({ response: { requestId: socket.mismatchRequest.requestId, respondedAtUnixMs: "1", getWorkspace: {
      codexId: "other", workspaceRoot: "/wrong", accessState: { mutationStatus: "WORKSPACE_MUTATION_STATUS_ALLOWED", activeAgentCount: 0, generation: "1" },
    } } }) });
    await expect(get).rejects.toThrow(/does not match/);
    const read = controller.readWorkspaceTextFile("c", "wanted.txt");
    socket.emit("message", { data: JSON.stringify({ response: { requestId: socket.mismatchRequest.requestId, respondedAtUnixMs: "2", readWorkspaceTextFile: {
      entry: { relativePath: "other.txt", name: "other.txt", kind: "WORKSPACE_ENTRY_KIND_REGULAR_FILE", sizeBytes: "1", modifiedAtUnixMs: "2", revision: "wrong" }, utf8Text: "wrong",
    } } }) });
    await expect(read).rejects.toThrow(/does not match/);
    expect(controller.getState().workspaceByCodex.c).toMatchObject({ root: "", accessState: null, openFile: null });
    controller.dispose();
  });

  it("keeps a write response after an access event and uses its new revision for the next save", async () => {
    const socket = new HostSocket([]);
    const send = socket.send.bind(socket);
    socket.send = (raw) => {
      const frame = JSON.parse(raw);
      if (frame.request?.writeWorkspaceTextFile && !socket.delayedWrite) { socket.delayedWrite = frame.request; return; }
      send(raw);
    };
    const controller = createCodexRemoteController({ storage: null, socketFactory: () => socket });
    await controller.connect({ url: "ws://127.0.0.1/connect" });
    await controller.readWorkspaceTextFile("c", "note.txt");
    const write = controller.writeWorkspaceTextFile({ codexId: "c", relativePath: "note.txt", utf8Text: "new", expectedRevision: "r1", expectedQuiescenceToken: "q", condition: "WORKSPACE_WRITE_CONDITION_UPSERT" });
    socket.emit("message", { data: JSON.stringify({ event: {
      codexId: "c", eventSeq: "8", occurredAtUnixMs: "8",
      workspaceAccessStateUpdated: { accessState: { mutationStatus: "WORKSPACE_MUTATION_STATUS_ALLOWED", activeAgentCount: 0, quiescenceToken: "q2", observedAtUnixMs: "8", generation: "2" } },
    } }) });
    socket.emit("message", { data: JSON.stringify({ response: { requestId: socket.delayedWrite.requestId, respondedAtUnixMs: "9", writeWorkspaceTextFile: {
      entry: { relativePath: "note.txt", name: "note.txt", kind: "WORKSPACE_ENTRY_KIND_REGULAR_FILE", sizeBytes: "3", modifiedAtUnixMs: "9", revision: "r2", textViewable: true, textEditable: true }, deduplicated: false,
    } } }) });
    await write;
    expect(controller.getState().workspaceByCodex.c).toMatchObject({ accessState: { generation: "2", quiescenceToken: "q2" }, openFile: { entry: { revision: "r2" }, utf8Text: "new" }, revision: "r2" });
    await controller.writeWorkspaceTextFile({ codexId: "c", relativePath: "note.txt", utf8Text: "newer", expectedRevision: controller.getState().workspaceByCodex.c.revision, expectedQuiescenceToken: "q2", condition: "WORKSPACE_WRITE_CONDITION_UPSERT" });
    expect(socket.lastRequest.writeWorkspaceTextFile.expectedRevision).toBe("r2");
    controller.dispose();
  });

  it("uses RESET workspace access state over an older in-flight GetWorkspace response", async () => {
    const socket = new HostSocket([]);
    socket.resetAccessState = { mutationStatus: "WORKSPACE_MUTATION_STATUS_ALLOWED", activeAgentCount: 0, quiescenceToken: "reset-7", observedAtUnixMs: "7", generation: "7" };
    const send = socket.send.bind(socket);
    socket.send = (raw) => {
      const frame = JSON.parse(raw);
      if (frame.request?.getWorkspace) { socket.delayedWorkspace = frame.request; return; }
      send(raw);
    };
    const controller = createCodexRemoteController({ storage: null, socketFactory: () => socket });
    await controller.connect({ url: "ws://127.0.0.1/connect" });
    expect(controller.getState().workspaceByCodex.c.accessState).toMatchObject({ generation: "7", quiescenceToken: "reset-7" });
    const get = controller.getWorkspace("c");
    socket.emit("message", { data: JSON.stringify({ response: { requestId: socket.delayedWorkspace.requestId, respondedAtUnixMs: "8", getWorkspace: {
      codexId: "c", workspaceRoot: "/work/c", accessState: { mutationStatus: "WORKSPACE_MUTATION_STATUS_ALLOWED", activeAgentCount: 0, quiescenceToken: "old-6", observedAtUnixMs: "6", generation: "6" },
    } } }) });
    await get;
    expect(controller.getState().workspaceByCodex.c.accessState).toMatchObject({ generation: "7", quiescenceToken: "reset-7" });
    controller.dispose();
  });

  it("exposes selected and explicit foreground Codex IDs for Pong lease renewal", async () => {
    const controller = createCodexRemoteController({ storage: null, socketFactory: () => new HostSocket([]) });
    await controller.connect({ url: "ws://127.0.0.1/connect" });
    controller.setForegroundCodexIds(["extra", "c", "extra", ""]);
    expect(controller.getForegroundCodexIds()).toEqual(["c", "extra"]);
    controller.dispose();
  });

  it("projects a watched CodexUpdated management state into the session list", async () => {
    const socket = new HostSocket([]);
    const controller = createCodexRemoteController({ storage: null, socketFactory: () => socket });
    await controller.connect({ url: "ws://127.0.0.1/connect" });
    socket.emit("message", { data: JSON.stringify({ event: {
      codexId: "c", eventSeq: "8", occurredAtUnixMs: "8",
      codexUpdated: { codex: { codexId: "c", status: "CODEX_STATUS_RUNNING", managementState: "MANAGEMENT_STATE_EXPIRING_SOON", managedUntilUnixMs: "999" } },
    } }) });
    expect(controller.getState().codexes).toMatchObject([{ codexId: "c", managementState: "MANAGEMENT_STATE_EXPIRING_SOON", managedUntilUnixMs: "999" }]);
    controller.dispose();
  });

  it("renames then forgets a Codex without leaving local state behind", async () => {
    const socket = new HostSocket([]);
    const controller = createCodexRemoteController({ storage: null, socketFactory: () => socket });
    await controller.connect({ url: "ws://127.0.0.1/connect" });
    await controller.renameCodex("c", "Renamed");
    expect(controller.getState().codexes).toMatchObject([{ codexId: "c", title: "Renamed" }]);
    controller.setDraft("c", "draft");
    await controller.getWorkspace("c");
    await controller.forgetCodex("c");
    const state = controller.getState();
    expect(state.selectedCodexId).toBe("");
    expect(state.codexes).toEqual([]);
    for (const keyed of [state.viewsByCodex, state.watchByCodex, state.workspaceByCodex, state.historyByCodex, state.draftsByCodex]) expect(keyed.c).toBeUndefined();
    controller.dispose();
  });

  it("removes a Codex on its terminal forgotten event", async () => {
    const socket = new HostSocket([]);
    const controller = createCodexRemoteController({ storage: null, socketFactory: () => socket });
    await controller.connect({ url: "ws://127.0.0.1/connect" });
    controller.setDraft("c", "draft");
    await controller.getWorkspace("c");
    socket.emit("message", { data: JSON.stringify({ event: {
      codexId: "c", eventSeq: "8", occurredAtUnixMs: "8", codexForgotten: {},
    } }) });
    const state = controller.getState();
    expect(state.selectedCodexId).toBe("");
    expect(state.codexes).toEqual([]);
    for (const keyed of [state.viewsByCodex, state.watchByCodex, state.workspaceByCodex, state.historyByCodex, state.draftsByCodex]) expect(keyed.c).toBeUndefined();
    controller.dispose();
  });
});
