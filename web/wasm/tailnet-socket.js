const CONNECTING = 0;
const OPEN = 1;
const CLOSING = 2;
const CLOSED = 3;

function wait(milliseconds) {
  return new Promise((resolve) => setTimeout(resolve, milliseconds));
}

export async function loadCodexRemoteTailnet({ wasmURL = "/codex-remote-tailnet.wasm", timeoutMs = 30_000 } = {}) {
  if (typeof globalThis.newCodexRemoteTailnet === "function") return globalThis.newCodexRemoteTailnet;
  if (typeof globalThis.Go !== "function") {
    throw new Error("Go WASM runtime is missing; run scripts/build-web-wasm.sh before starting Vite");
  }
  if (typeof globalThis.newCodexRemoteTailnet !== "function") {
    const go = new globalThis.Go();
    let result;
    try {
      result = await WebAssembly.instantiateStreaming(fetch(wasmURL), go.importObject);
    } catch {
      const response = await fetch(wasmURL);
      if (!response.ok) throw new Error(`Tailnet WASM is unavailable (${response.status}); run scripts/build-web-wasm.sh`);
      result = await WebAssembly.instantiate(await response.arrayBuffer(), go.importObject);
    }
    go.run(result.instance).catch((error) => console.error("Tailnet WASM stopped", error));
  }
  const deadline = Date.now() + timeoutMs;
  while (typeof globalThis.newCodexRemoteTailnet !== "function" && Date.now() < deadline) await wait(10);
  if (typeof globalThis.newCodexRemoteTailnet !== "function") throw new Error("Tailnet WASM did not initialize");
  return globalThis.newCodexRemoteTailnet;
}

class TailnetSocket {
  constructor(client) {
    this.client = client;
    this.readyState = CONNECTING;
    this.listeners = new Map();
  }
  addEventListener(name, listener) {
    if (!this.listeners.has(name)) this.listeners.set(name, new Set());
    this.listeners.get(name).add(listener);
  }
  removeEventListener(name, listener) { this.listeners.get(name)?.delete(listener); }
  emit(name, event = {}) { for (const listener of this.listeners.get(name) || []) listener(event); }
  send(text) {
    if (this.readyState !== OPEN) throw new Error("Tailnet Host socket is not open");
    this.client.ipn.send(text).catch((error) => this.client.failSocket(error));
  }
  close(_code = 1000, reason = "client closed") {
    if (this.readyState >= CLOSING) return;
    this.readyState = CLOSING;
    this.client.ipn.close();
    this.client.closeSocket(reason);
  }
}

export async function createTailnetClient({
  wasmURL,
  controlURL,
  authKey,
  hostname = "codex-remote-web",
  storage = globalThis.localStorage,
  onTailnetState,
  onLoginURL,
  onDiagnostic = (message) => console.info(`[Codex Remote] ${message}`),
} = {}) {
  const factory = await loadCodexRemoteTailnet({ wasmURL });
  const prefix = "codexRemote.tailnet.";
  const stateStorage = {
    getState(key) { try { return storage?.getItem(prefix + key) || ""; } catch { return ""; } },
    setState(key, value) { try { storage?.setItem(prefix + key, value); } catch { /* in-memory fallback remains usable */ } },
  };
  const config = { hostname, stateStorage };
  if (controlURL) config.controlURL = controlURL;
  if (authKey) config.authKey = authKey;
  const ipn = factory(config);
  if (ipn instanceof Error) throw ipn;
  let state = "NoState";
  let loginURL = "";
  let socket = null;
  let loginStarted = false;
  const stateWaiters = new Set();
  const subscribers = new Set();

  const publish = () => {
    const snapshot = { state, loginURL };
    onTailnetState?.(state);
    for (const subscriber of subscribers) subscriber(snapshot);
  };

  const client = {
    ipn,
    get state() { return state; },
    get loginURL() { return loginURL; },
    subscribe(listener) { subscribers.add(listener); return () => subscribers.delete(listener); },
    login() { loginStarted = true; ipn.login(); },
    logout() { ipn.logout(); },
    openLogin() {
      if (!loginURL) throw new Error("Tailscale login URL is not ready");
      globalThis.open(loginURL, "_blank", "noopener,noreferrer");
    },
    async waitUntilRunning(timeoutMs = 120_000) {
      if (state === "Running") return;
      if (state === "NeedsLogin" && !loginStarted) client.login();
      await new Promise((resolve, reject) => {
        const timer = setTimeout(() => { stateWaiters.delete(done); reject(new Error(`Tailnet did not become ready (state: ${state})`)); }, timeoutMs);
        const done = (next) => {
          if (next === "NeedsLogin" && !loginStarted) client.login();
          if (next !== "Running") return;
          clearTimeout(timer); stateWaiters.delete(done); resolve();
        };
        stateWaiters.add(done);
      });
    },
    socketFactory: async (url) => {
      if (socket && socket.readyState < CLOSING) socket.close(1000, "replaced");
      await client.waitUntilRunning();
      socket = new TailnetSocket(client);
      try {
        await ipn.connect(url);
        if (socket.readyState === CONNECTING) { socket.readyState = OPEN; socket.emit("open"); }
        return socket;
      } catch (error) {
        socket.readyState = CLOSED; socket.emit("error", { error }); socket.emit("close", { reason: String(error) });
        throw new Error(String(error));
      }
    },
    failSocket(error) {
      if (!socket || socket.readyState === CLOSED) return;
      socket.emit("error", { error }); client.closeSocket(String(error));
    },
    closeSocket(reason = "closed") {
      if (!socket || socket.readyState === CLOSED) return;
      socket.readyState = CLOSED; socket.emit("close", { reason });
    },
  };

  ipn.run({
    notifyState(next) {
      state = next; publish();
      for (const waiter of [...stateWaiters]) waiter(next);
    },
    notifyNetMap() {},
    notifyBrowseToURL(url) {
      loginURL = url; onLoginURL?.(url); publish();
    },
    notifyPanicRecover(error) { client.failSocket(new Error(error)); },
    notifyDiagnostic(message) { onDiagnostic?.(message); },
    notifySocketState(next, detail) {
      if (!socket) return;
      if (next === "open" && socket.readyState === CONNECTING) { socket.readyState = OPEN; socket.emit("open"); }
      else if (next === "error") client.failSocket(new Error(detail));
      else if (next === "closed") client.closeSocket(detail);
    },
    notifyMessage(data) { if (socket?.readyState === OPEN) socket.emit("message", { data }); },
  });
  return client;
}

export function createTailnetSocketFactory(client) {
  if (!client?.socketFactory) throw new Error("a running Tailnet client is required");
  return client.socketFactory;
}
