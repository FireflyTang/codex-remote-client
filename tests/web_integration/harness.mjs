import { appendFile, chmod, mkdir } from "node:fs/promises";
import { spawn } from "node:child_process";
import { once } from "node:events";
import http from "node:http";
import net from "node:net";
import path from "node:path";
import { fileURLToPath } from "node:url";

const here = path.dirname(fileURLToPath(import.meta.url));
const root = path.resolve(here, "../..");
const defaultHost = "codex-remote-linux:80";

function redactEvidenceText(value) {
  return String(value || "")
    .replace(/(?:wss?|https?):\/\/[^\s"']+/gi, "[URL_REDACTED]")
    .replace(/\b(?:token|secret|password|authorization|cookie)=?[^\s,;]+/gi, "[REDACTED]");
}

function targetAddress(value = process.env.CODEX_REMOTE_INTEGRATION_HOST || defaultHost) {
  const raw = value.replace(/^wss?:\/\//, "").replace(/^https?:\/\//, "").replace(/\/.*$/, "");
  const colon = raw.lastIndexOf(":");
  if (colon < 1) return { host: raw, port: 80 };
  const port = Number(raw.slice(colon + 1));
  if (!Number.isInteger(port) || port < 1 || port > 65535) throw new Error(`invalid CODEX_REMOTE_INTEGRATION_HOST: ${value}`);
  return { host: raw.slice(0, colon), port };
}

async function evidenceSink() {
  const run = process.env.CODEX_REMOTE_INTEGRATION_EVIDENCE_DIR
    || path.join(here, ".work", `${new Date().toISOString().replace(/[:.]/g, "-")}-${process.pid}`);
  await mkdir(run, { recursive: true });
  await chmod(run, 0o700);
  const file = path.join(run, "events.jsonl");
  return {
    dir: run,
    async write(event, fields = {}) {
      await appendFile(file, `${JSON.stringify({ at: new Date().toISOString(), event, ...fields })}\n`, { mode: 0o600 });
      await chmod(file, 0o600);
    },
  };
}

async function waitForURL(child, sink, label) {
  let output = "";
  let settled = false;
  return new Promise((resolve, reject) => {
    const fail = (error) => {
      if (settled) return;
      settled = true;
      reject(new Error(redactEvidenceText(error?.message || error)));
    };
    const timer = setTimeout(() => fail(new Error(`${label} did not announce a URL: ${redactEvidenceText(output)}`)), 15_000);
    const read = (chunk) => {
      const text = chunk.toString();
      output += text;
      sink.write(`${label}-output`, { text: redactEvidenceText(text) }).catch(() => {});
      const url = output.match(/https?:\/\/[^\s]+/i)?.[0];
      if (!url || settled) return;
      settled = true;
      clearTimeout(timer);
      resolve(url.replace(/\/$/, ""));
    };
    child.stdout.on("data", read);
    child.stderr.on("data", read);
    child.once("error", fail);
    child.once("exit", (code, signal) => fail(new Error(`${label} exited before ready (${code ?? signal}): ${redactEvidenceText(output)}`)));
  });
}

async function stopChild(child) {
  if (!child || child.exitCode !== null) return;
  const signal = (value) => {
    try {
      if (process.platform !== "win32" && child.pid) process.kill(-child.pid, value);
      else child.kill(value);
    } catch { child.kill(value); }
  };
  const wait = (timeout) => Promise.race([once(child, "exit"), new Promise((resolve) => setTimeout(resolve, timeout))]);
  signal("SIGTERM");
  await wait(2_000);
  if (child.exitCode === null) {
    signal("SIGKILL");
    if (child.exitCode === null) await once(child, "exit");
  }
}

async function closeServer(server, sockets = new Set()) {
  for (const socket of sockets) socket.destroy();
  await Promise.race([
    new Promise((resolve) => { try { server.close(() => resolve()); } catch { resolve(); } }),
    new Promise((resolve) => setTimeout(resolve, 2_000)),
  ]);
}

async function startPreviewWrapper(targetURL) {
  const target = new URL(targetURL);
  const sockets = new Set();
  const server = http.createServer((request, response) => {
    if (request.url === "/favicon.ico") {
      response.writeHead(204); response.end();
      return;
    }
    const upstream = http.request({
      hostname: target.hostname, port: target.port, method: request.method,
      path: request.url, headers: { ...request.headers, host: target.host },
    }, (upstreamResponse) => {
      response.writeHead(upstreamResponse.statusCode || 502, upstreamResponse.headers);
      upstreamResponse.pipe(response);
    });
    upstream.on("error", () => { if (!response.headersSent) response.writeHead(502); response.end(); });
    request.pipe(upstream);
  });
  server.on("connection", (socket) => { sockets.add(socket); socket.once("close", () => sockets.delete(socket)); });
  await new Promise((resolve, reject) => { server.once("error", reject); server.listen(0, "127.0.0.1", resolve); });
  const address = server.address();
  return {
    pageURL: `http://127.0.0.1:${address.port}`,
    async stop() {
      await closeServer(server, sockets);
    },
  };
}

/** Start a byte-for-byte TCP bridge so the browser's loopback-only seam reaches a real Host. */
export async function startProxy({ target = process.env.CODEX_REMOTE_INTEGRATION_HOST || defaultHost, sink } = {}) {
  sink ||= await evidenceSink();
  const address = targetAddress(target);
  const sockets = new Set();
  const server = net.createServer((browser) => {
    const upstream = net.createConnection(address);
    sockets.add(browser);
    sockets.add(upstream);
    const remove = () => { sockets.delete(browser); sockets.delete(upstream); };
    browser.once("close", remove);
    upstream.once("close", remove);
    const close = (error) => {
      if (error) sink.write("proxy-error", { message: redactEvidenceText(error.message) }).catch(() => {});
      browser.destroy();
      upstream.destroy();
    };
    browser.on("error", close);
    upstream.on("error", close);
    browser.pipe(upstream);
    upstream.pipe(browser);
  });
  await new Promise((resolve, reject) => { server.once("error", reject); server.listen(0, "127.0.0.1", resolve); });
  const local = server.address();
  const wsURL = `ws://127.0.0.1:${local.port}/connect`;
  await sink.write("proxy-ready", { target: "[TARGET_REDACTED]", wsURL });
  return {
    wsURL,
    evidenceDir: sink.dir,
    async stop() {
      await closeServer(server, sockets);
      await sink.write("proxy-stopped");
    },
  };
}

/** Serve web/dist with Vite preview.  The test runner is responsible for building it first. */
export async function startPreview({ sink } = {}) {
  sink ||= await evidenceSink();
  const vite = path.join(root, "web", "node_modules", ".bin", "vite");
  const child = spawn(vite, ["preview", "--host", "127.0.0.1", "--port", "0"], {
    cwd: path.join(root, "web"), stdio: ["ignore", "pipe", "pipe"], detached: process.platform !== "win32",
  });
  try {
    const viteURL = await waitForURL(child, sink, "vite-preview");
    const wrapper = await startPreviewWrapper(viteURL);
    const pageURL = wrapper.pageURL;
    await sink.write("preview-ready", { pageURL });
    return { pageURL, async stop() {
      try { await wrapper.stop(); } finally { await stopChild(child); await sink.write("preview-stopped"); }
    } };
  } catch (error) {
    await stopChild(child);
    throw error;
  }
}

export async function startRealHostHarness(options = {}) {
  const sink = await evidenceSink();
  const proxy = await startProxy({ ...options, sink });
  try {
    const preview = await startPreview({ sink });
    return {
      ...proxy,
      ...preview,
      record(event, fields = {}) { return sink.write(event, fields); },
      async stop() { await Promise.allSettled([preview.stop(), proxy.stop()]); },
    };
  } catch (error) {
    await proxy.stop();
    throw error;
  }
}

export const start = startRealHostHarness;
export async function stop(harness) { await harness?.stop?.(); }

export async function connect(page, harness) {
  const directURL = `${harness.pageURL}/?direct=${encodeURIComponent(harness.wsURL)}`;
  await page.goto(directURL);
  await page.getByLabel("Host WebSocket 地址").fill(harness.wsURL);
  await page.getByRole("button", { name: "连接 Host" }).click();
  await page.getByRole("button", { name: "断开" }).waitFor({ timeout: 15_000 });
  return directURL;
}

export function collectBrowserIssues(page) {
  const issues = [];
  page.on("pageerror", (error) => issues.push(`pageerror: ${error.message}`));
  page.on("console", (message) => { if (message.type() === "error") issues.push(`console: ${message.text()}`); });
  return issues;
}
