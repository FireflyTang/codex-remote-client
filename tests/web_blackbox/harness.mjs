import { spawn } from "node:child_process";
import { once } from "node:events";
import path from "node:path";

const here = path.dirname(new URL(import.meta.url).pathname);
const root = path.resolve(here, "../..");

export async function startFixture() {
  const binary = process.env.WEB_FAKE_HOST_BIN || path.join(root, ".tmp", "web-fake-host");
  const child = spawn(binary, ["-listen", "127.0.0.1:0", "-web-root", path.join(root, "web/dist")], {
    cwd: root,
    stdio: ["ignore", "pipe", "pipe"],
  });
  let stdout = "";
  let stderr = "";
  child.stderr.on("data", (chunk) => { stderr += chunk; });
  const ready = new Promise((resolve, reject) => {
    const timer = setTimeout(() => reject(new Error(`fake Host did not start: ${stderr}`)), 10_000);
    child.stdout.on("data", (chunk) => {
      stdout += chunk;
      const page = stdout.match(/PAGE_URL=(\S+)/)?.[1];
      const ws = stdout.match(/WS_URL=(\S+)/)?.[1];
      if (page && ws) {
        clearTimeout(timer);
        resolve({ pageURL: page, wsURL: ws });
      }
    });
    child.once("exit", (code) => {
      clearTimeout(timer);
      reject(new Error(`fake Host exited ${code}: ${stderr}`));
    });
  });
  const urls = await ready;
  return {
    ...urls,
    async admin(pathname, options = {}) {
      const response = await fetch(`${urls.pageURL}/admin/${pathname}`, { method: "POST", ...options });
      if (!response.ok) throw new Error(`admin ${pathname}: ${response.status}`);
    },
    async state() {
      const response = await fetch(`${urls.pageURL}/admin/state`);
      if (!response.ok) throw new Error(`admin state: ${response.status}`);
      return response.json();
    },
    async stop() {
      if (child.exitCode !== null) return;
      child.kill("SIGTERM");
      await Promise.race([once(child, "exit"), new Promise((resolve) => setTimeout(resolve, 2000))]);
      if (child.exitCode === null) child.kill("SIGKILL");
    },
  };
}

export async function connect(page, fixture) {
  await page.goto(`${fixture.pageURL}/?direct=${encodeURIComponent(fixture.wsURL)}`);
  await page.getByLabel("Host WebSocket 地址").fill(fixture.wsURL);
  await page.getByRole("button", { name: "连接 Host" }).click();
  try {
    await page.getByText("Browser Fake Host").waitFor({ timeout: 5_000 });
  } catch (error) {
    const state = await fixture.state();
    throw new Error(`${error.message}\nFake Host state: ${JSON.stringify(state)}`);
  }
  await page.getByRole("navigation", { name: "Codex 会话" }).getByText("Alpha workspace", { exact: true }).waitFor();
}

export function collectBrowserIssues(page) {
  const issues = [];
  page.on("pageerror", (error) => issues.push(`pageerror: ${error.message}`));
  page.on("console", (message) => {
    if (message.type() === "error") issues.push(`console: ${message.text()}`);
  });
  return issues;
}

export function lastRequest(state, operation) {
  return [...state.requests].reverse().find((request) => request.operation === operation);
}
