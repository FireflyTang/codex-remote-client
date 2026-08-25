import { test, expect } from "@playwright/test";
import { collectBrowserIssues, connect, lastRequest, startFixture } from "./harness.mjs";

let fixture;
let browserIssues;

function crc32(buffer) {
  let value = 0xffffffff;
  for (const byte of buffer) { value ^= byte; for (let bit = 0; bit < 8; bit += 1) value = (value >>> 1) ^ (0xedb88320 & -(value & 1)); }
  return (value ^ 0xffffffff) >>> 0;
}

// A minimal valid stored ZIP lets the browser exercise the real archive
// contract without relying on an external ZIP program or test dependency.
function storedZip(name, text) {
  const filename = Buffer.from(name); const content = Buffer.from(text); const crc = crc32(content);
  const local = Buffer.alloc(30); local.writeUInt32LE(0x04034b50, 0); local.writeUInt16LE(20, 4); local.writeUInt32LE(crc, 14); local.writeUInt32LE(content.length, 18); local.writeUInt32LE(content.length, 22); local.writeUInt16LE(filename.length, 26);
  const central = Buffer.alloc(46); central.writeUInt32LE(0x02014b50, 0); central.writeUInt16LE(20, 4); central.writeUInt16LE(20, 6); central.writeUInt32LE(crc, 16); central.writeUInt32LE(content.length, 20); central.writeUInt32LE(content.length, 24); central.writeUInt16LE(filename.length, 28); central.writeUInt32LE(0, 42);
  const offset = local.length + filename.length + content.length; const end = Buffer.alloc(22); end.writeUInt32LE(0x06054b50, 0); end.writeUInt16LE(1, 8); end.writeUInt16LE(1, 10); end.writeUInt32LE(central.length + filename.length, 12); end.writeUInt32LE(offset, 16);
  return Buffer.concat([local, filename, content, central, filename, end]);
}

async function openProject(page) {
  const before = (await fixture.state()).requests.filter((request) => request.operation === "listDirectories").length;
  await page.getByRole("button", { name: "打开项目" }).click();
  const dialog = page.getByRole("dialog", { name: "打开项目" });
  const browser = dialog.getByRole("region", { name: "目录浏览器" });
  const refresh = browser.getByRole("button", { name: "刷新" });
  await expect(browser).toBeVisible();
  await expect.poll(async () => (await fixture.state()).requests.filter((request) => request.operation === "listDirectories").length).toBeGreaterThan(before);
  await expect(refresh).toBeEnabled();
	// Wait for the response-driven dialog rerender before asserting the real
	// keyboard target; focusing the pre-response button races replacement.
	await page.waitForTimeout(80);
  await refresh.focus();
  await expect(refresh).toBeFocused();
  return dialog;
}

async function loadDirectoryThrough(dialog, control, path) {
  const before = (await fixture.state()).requests.filter((request) => request.operation === "listDirectories").length;
  await control.click();
  await expect.poll(async () => (await fixture.state()).requests.filter((request) => request.operation === "listDirectories").length).toBeGreaterThan(before);
  await expect(dialog.locator(".chosen-directory code")).toHaveAttribute("title", path);
  await expect(dialog.getByRole("button", { name: "刷新" })).toBeEnabled();
}

async function chooseListedProject(page, cwd) {
  const dialog = await openProject(page);
  const browser = dialog.getByRole("region", { name: "目录浏览器" });
  const parts = cwd.split("/").filter(Boolean);
  expect(parts[0]).toBe("work");
  await loadDirectoryThrough(dialog, browser.getByRole("navigation", { name: "当前目录" }).getByRole("button", { name: "work", exact: true }), "/work");
  let current = "/work";
  for (const part of parts.slice(1)) {
    current += `/${part}`;
    await loadDirectoryThrough(dialog, browser.locator(".directory-list").getByRole("button", { name: new RegExp(`${part.replace(/[.*+?^${}()|[\\]\\]/g, "\\$&")}$`) }), current);
  }
  await browser.getByRole("button", { name: "选择当前目录" }).click();
  return dialog;
}

async function enterProjectPath(page, cwd) {
  const dialog = await openProject(page);
  const toggle = dialog.getByRole("button", { name: "输入路径" });
  await toggle.click();
  await expect(toggle).toHaveAttribute("aria-expanded", "true");
  const input = dialog.getByLabel("手工输入项目目录");
  await expect(input).toBeVisible();
  await input.fill(cwd);
  return dialog;
}

async function startHistoryHandoff(page, result, delayMs = 900) {
  await fixture.admin(`history-handoff?codexId=codex-alpha&delayMs=${delayMs}&result=${result}`);
  const before = (await fixture.state()).requests.filter((request) => request.operation === "listHistory" && request.payload.codexId === "codex-alpha").length;
  await page.getByLabel("任务内容").fill(`History handoff ${result}`);
  await page.getByRole("button", { name: "发送" }).click();
  await expect(page.getByText("live bash output", { exact: true })).toBeVisible();
  const tool = page.getByRole("button", { name: /inspect_workspace/ });
  await expect(tool).toBeVisible();
  await expect(page.getByText("tool result from live stream", { exact: true })).toBeVisible();
  await expect.poll(async () => (await fixture.state()).requests.filter((request) => request.operation === "listHistory" && request.payload.codexId === "codex-alpha").length).toBeGreaterThan(before);
}

async function expandItem(button) {
  if (await button.getAttribute("aria-expanded") !== "true") await button.click();
}

async function expectRetainedTerminalTurn(page, { historyFinal = null } = {}) {
  const command = page.getByRole("button", { name: /bash -lc printf handoff-output/ });
  const tool = page.getByRole("button", { name: /inspect_workspace/ });
  await expect(command).toHaveCount(1);
  await expect(tool).toHaveCount(1);
  const terminalCard = page.locator(".activity-card").filter({ has: command });
  await expect(terminalCard).toHaveCount(1);
  await expect(terminalCard.getByText("任务完成", { exact: true })).toBeVisible();
  await expect(page.getByText("Codex 正在工作", { exact: true })).toHaveCount(0);
  await expect(page.locator(".composer-wrap").getByRole("button", { name: /停止/ })).toHaveCount(0);
  await expandItem(command);
  await expect(terminalCard.getByText("live bash output", { exact: true })).toBeVisible();
  await expandItem(tool);
  await expect(terminalCard.getByText("tool result from live stream", { exact: true })).toBeVisible();
  const final = page.getByText("Final agent message from thin history", { exact: true });
  if (historyFinal !== null) await expect(final).toHaveCount(historyFinal ? 1 : 0);
  if (historyFinal) {
    const turn = page.locator(".conversation-turn").filter({ has: command }).filter({ has: final });
    await expect(turn).toHaveCount(1);
  }
}

test.beforeEach(async ({ page }) => {
  browserIssues = collectBrowserIssues(page);
  fixture = await startFixture();
  await connect(page, fixture);
});

test.afterEach(async () => {
  const issues = [...browserIssues];
  await fixture?.stop();
  expect(issues, "unexpected browser console error, pageerror, or unhandled rejection").toEqual([]);
});

test("connects through the explicit loopback seam and renders multiple Codex sessions plus all seven item kinds", async ({ page }) => {
  await expect(page.getByRole("navigation", { name: "Codex 会话" })).toContainText("Alpha workspace");
  await expect(page.getByRole("navigation", { name: "Codex 会话" })).toContainText("Beta approvals");
  await expect(page.getByRole("button", { name: "打开项目" })).toHaveCount(1);
  await expect(page.getByRole("button", { name: /新建 Codex|导入 Session/ })).toHaveCount(0);
  await expect(page.getByText("Inspect the browser client")).toBeVisible();
  await expect(page.getByText("The browser client is ready.")).toBeVisible();
  await expect(page.getByRole("main").getByText("history page bounded", { exact: true })).toBeVisible();
  await expect(page.getByRole("main").getByText("turn history clipped", { exact: true })).toBeVisible();
  await expect(page.getByRole("main").getByText("item history partial", { exact: true })).toBeVisible();
  await expect(page.getByRole("region", { name: "分析摘要" })).toBeVisible();
  await expect(page.getByText("Connect to Host")).toBeVisible();
  await expect(page.getByRole("button", { name: /go test \.\/\.\.\./ })).toBeVisible();
  await expect(page.getByRole("button", { name: /read_file/ })).toBeVisible();
  await expect(page.getByRole("region", { name: "文件修改" }).first()).toBeVisible();
  await page.getByRole("button", { name: /go test \.\/\.\.\./ }).click();
  await expect(page.getByText("ok all packages")).toBeVisible();
  await expect(page.getByText("web/src/App.jsx")).toBeVisible();

  await expect.poll(async () => (await fixture.state()).watchLog.filter((entry) => entry.codexId === "codex-beta").length).toBeGreaterThan(0);
  const state = await fixture.state();
  expect(state.clientHello[0]).toMatchObject({ clientName: "codex-remote-web", protocolVersion: { major: 1, minor: 1, patch: 2 } });
  await expect.poll(async () => (await fixture.state()).pongs).toBeGreaterThan(0);
	await fixture.admin("ping");
	await expect.poll(async () => (await fixture.state()).foregroundPongs.some((ids) => ids.includes("codex-alpha"))).toBeTruthy();
  expect(state.watchLog.filter((entry) => entry.codexId === "codex-alpha" && entry.mode === "WATCH_MODE_RESET")).toHaveLength(1);
  expect(state.watchLog.some((entry) => entry.codexId === "codex-beta" && entry.mode === "WATCH_MODE_RESET")).toBeTruthy();
  for (const connectionId of new Set(state.watchLog.map((entry) => entry.connectionId))) {
    const generation = state.watchLog.filter((entry) => entry.connectionId === connectionId);
    expect(new Set(generation.map((entry) => entry.codexId)).size, JSON.stringify(generation)).toBe(generation.length);
  }
});

test("places desktop edge toggles at the vertical midpoint and persists collapsed side panels across reload", async ({ page }) => {
  await page.setViewportSize({ width: 1440, height: 900 });
  const left = page.locator(".session-rail");
  const right = page.locator(".context-panel");
  const leftToggle = page.getByRole("button", { name: "收起会话栏" });
  const rightToggle = page.getByRole("button", { name: "收起项目面板" });
  const leftID = await left.getAttribute("id");
  const rightID = await right.getAttribute("id");
  expect(leftID).toBeTruthy();
  expect(rightID).toBeTruthy();
  await expect(leftToggle).toHaveAttribute("aria-expanded", "true");
  await expect(leftToggle).toHaveAttribute("aria-controls", leftID);
  await expect(rightToggle).toHaveAttribute("aria-expanded", "true");
  await expect(rightToggle).toHaveAttribute("aria-controls", rightID);
  const [leftBox, rightBox, leftToggleBox, rightToggleBox] = await Promise.all([left.boundingBox(), right.boundingBox(), leftToggle.boundingBox(), rightToggle.boundingBox()]);
  expect(Math.abs((leftToggleBox.x + leftToggleBox.width / 2) - (leftBox.x + leftBox.width))).toBeLessThanOrEqual(32);
  expect(Math.abs((rightToggleBox.x + rightToggleBox.width / 2) - rightBox.x)).toBeLessThanOrEqual(32);
  expect(Math.abs((leftToggleBox.y + leftToggleBox.height / 2) - 450)).toBeLessThanOrEqual(70);
  expect(Math.abs((rightToggleBox.y + rightToggleBox.height / 2) - 450)).toBeLessThanOrEqual(70);

  await leftToggle.click();
  await rightToggle.click();
  await expect.poll(async () => (await left.boundingBox())?.width || 0).toBeLessThanOrEqual(10);
  await expect.poll(async () => (await right.boundingBox())?.width || 0).toBeLessThanOrEqual(10);
  await expect(page.getByRole("button", { name: "展开会话栏" })).toBeVisible();
  await expect(page.getByRole("button", { name: "展开项目面板" })).toBeVisible();
  const expandLeft = page.getByRole("button", { name: "展开会话栏" });
  const expandRight = page.getByRole("button", { name: "展开项目面板" });
  await expect(expandLeft).toHaveAttribute("aria-expanded", "false");
  await expect(expandLeft).toHaveAttribute("aria-controls", leftID);
  await expect(expandRight).toHaveAttribute("aria-expanded", "false");
  await expect(expandRight).toHaveAttribute("aria-controls", rightID);
  await expect(left).toHaveAttribute("aria-hidden", "true");
  await expect(left).toHaveAttribute("inert", "");
  await expect(right).toHaveAttribute("aria-hidden", "true");
  await expect(right).toHaveAttribute("inert", "");
  await left.locator("button").first().evaluate((element) => element.focus());
  expect(await page.evaluate((id) => document.activeElement?.closest(`#${id}`) !== null, leftID)).toBe(false);
  await right.locator("button").first().evaluate((element) => element.focus());
  expect(await page.evaluate((id) => document.activeElement?.closest(`#${id}`) !== null, rightID)).toBe(false);
  await expandLeft.focus();
  await page.keyboard.press("Tab");
  expect(await page.evaluate(([leftPanelID, rightPanelID]) => Boolean(document.activeElement?.closest(`#${leftPanelID},#${rightPanelID}`)), [leftID, rightID])).toBe(false);

  await page.reload();
  await page.getByLabel("Host WebSocket 地址").fill(fixture.wsURL);
  await page.getByRole("button", { name: "连接 Host" }).click();
  await expect(page.getByText("Browser Fake Host").first()).toBeVisible();
  await expect.poll(async () => (await page.locator(".session-rail").boundingBox())?.width || 0).toBeLessThanOrEqual(10);
  await expect.poll(async () => (await page.locator(".context-panel").boundingBox())?.width || 0).toBeLessThanOrEqual(10);
  await page.getByRole("button", { name: "展开会话栏" }).click();
  await page.getByRole("button", { name: "展开项目面板" }).click();
  await expect.poll(async () => (await page.locator(".session-rail").boundingBox())?.width || 0).toBeGreaterThan(200);
  await expect.poll(async () => (await page.locator(".context-panel").boundingBox())?.width || 0).toBeGreaterThan(200);
  await expect(page.locator(".session-rail")).not.toHaveAttribute("inert", "");
  await expect(page.locator(".context-panel")).not.toHaveAttribute("inert", "");
});

test("uses a 72px mobile rail to open mutually exclusive session and context drawers", async ({ page }) => {
  await page.setViewportSize({ width: 760, height: 900 });
  const mobileRail = page.locator(".mobile-toolrail");
  await expect(mobileRail).toBeVisible();
  const railBox = await mobileRail.boundingBox();
  expect(railBox.width).toBeGreaterThanOrEqual(70);
  expect(railBox.width).toBeLessThanOrEqual(74);
  const sessions = mobileRail.getByRole("button", { name: "打开会话栏" });
  const context = mobileRail.getByRole("button", { name: "打开项目面板" });
  const sessionDrawer = page.getByRole("navigation", { name: "Codex 会话" });
  const sessionPanel = page.locator(".session-rail");
  const contextDrawer = page.locator(".context-panel");
  const backdrop = page.locator(".drawer-backdrop");
  const workspace = page.locator(".workspace");
  const sessionPanelID = await sessionPanel.getAttribute("id");
  const contextPanelID = await contextDrawer.getAttribute("id");
  expect(sessionPanelID).toBeTruthy();
  expect(contextPanelID).toBeTruthy();
  await expect(sessions).toHaveAttribute("aria-expanded", "false");
  await expect(sessions).toHaveAttribute("aria-controls", sessionPanelID);
  await expect(context).toHaveAttribute("aria-expanded", "false");
  await expect(context).toHaveAttribute("aria-controls", contextPanelID);
  await expect(sessionPanel).toHaveAttribute("aria-hidden", "true");
  await expect(sessionPanel).toHaveAttribute("inert", "");
  await expect(contextDrawer).toHaveAttribute("aria-hidden", "true");
  await expect(contextDrawer).toHaveAttribute("inert", "");
  await sessions.focus();
  await page.keyboard.press("Tab");
  expect(await page.evaluate(([sessionID, contextID]) => Boolean(document.activeElement?.closest(`#${sessionID},#${contextID}`)), [sessionPanelID, contextPanelID])).toBe(false);

  await expect.poll(async () => { const box = await sessionPanel.boundingBox(); return box.x + box.width; }).toBeLessThanOrEqual(72);
  await expect.poll(async () => (await contextDrawer.boundingBox()).x).toBeGreaterThanOrEqual(760);
  await sessions.click();
  await expect(sessions).toHaveAttribute("aria-expanded", "true");
  await expect(context).toHaveAttribute("aria-expanded", "false");
  await expect.poll(async () => (await sessionPanel.boundingBox()).x).toBeGreaterThanOrEqual(70);
  await expect.poll(async () => (await contextDrawer.boundingBox()).x).toBeGreaterThanOrEqual(760);
  await expect(backdrop).toBeVisible();
  await expect(sessionPanel).not.toHaveAttribute("inert", "");
  await expect(contextDrawer).toHaveAttribute("inert", "");
  await expect(workspace).toHaveAttribute("inert", "");
  expect(await page.evaluate((id) => Boolean(document.activeElement?.closest(`#${id}`)), sessionPanelID)).toBe(true);
  await workspace.locator(".top-action").evaluate((element) => element.focus());
  expect(await page.evaluate(() => Boolean(document.activeElement?.closest(".workspace")))).toBe(false);
  await page.keyboard.press("Escape");
  await expect(sessions).toBeFocused();
  await expect(sessions).toHaveAttribute("aria-expanded", "false");

  await sessions.click();
  await expect.poll(async () => (await sessionPanel.boundingBox()).x).toBeGreaterThanOrEqual(70);
  await expect(backdrop).toBeVisible();
  await page.getByRole("button", { name: "关闭移动面板" }).click({ position: { x: 680, y: 20 } });
  await expect(sessions).toBeFocused();
  await expect.poll(async () => { const box = await sessionPanel.boundingBox(); return box.x + box.width; }).toBeLessThanOrEqual(72);

  await context.click();
  await expect(context).toHaveAttribute("aria-expanded", "true");
  await expect(sessions).toHaveAttribute("aria-expanded", "false");
  await expect.poll(async () => (await contextDrawer.boundingBox()).x).toBeLessThan(760);
  await expect(sessionPanel).toHaveAttribute("inert", "");
  await expect(contextDrawer).not.toHaveAttribute("inert", "");
  await expect(workspace).toHaveAttribute("inert", "");
  expect(await page.evaluate((id) => Boolean(document.activeElement?.closest(`#${id}`)), contextPanelID)).toBe(true);
  await page.keyboard.press("Escape");
  await expect(context).toBeFocused();
  await expect(context).toHaveAttribute("aria-expanded", "false");
  await expect(workspace).not.toHaveAttribute("inert", "");
});

test("moves focus from the mobile Session drawer into Open Project and restores it to a visible entry", async ({ page }) => {
  await page.setViewportSize({ width: 760, height: 900 });
  const toolrail = page.locator(".mobile-toolrail");
  const sessionsTrigger = toolrail.getByRole("button", { name: "打开会话栏" });
  const sessionPanel = page.locator(".session-rail");
  await sessionsTrigger.click();
  await expect(sessionPanel.getByRole("button", { name: "关闭会话栏" })).toBeFocused();

  await sessionPanel.getByRole("button", { name: "打开项目" }).click();
  const dialog = page.getByRole("dialog", { name: "打开项目" });
  await expect(dialog).toBeVisible();
  const browser = dialog.getByRole("region", { name: "目录浏览器" });
  const refresh = browser.getByRole("button", { name: "刷新" });
  await expect(browser).toBeVisible();
  await expect.poll(async () => (await fixture.state()).requests.filter((request) => request.operation === "listDirectories").length).toBeGreaterThan(0);
  await expect(refresh).toBeEnabled();
  await refresh.focus();
  await expect(refresh).toBeFocused();
  expect(await page.evaluate(() => Boolean(document.activeElement?.closest(".mobile-toolrail,.session-rail,.workspace")))).toBe(false);
  await expect(sessionPanel).toHaveAttribute("aria-hidden", "true");
  await expect(sessionPanel).toHaveAttribute("inert", "");

  await dialog.getByRole("button", { name: "关闭" }).click();
  await expect(dialog).toHaveCount(0);
  const restored = toolrail.getByRole("button", { name: "打开项目", exact: true });
  await expect(restored).toBeFocused();
  await expect(restored).toBeVisible();
  await expect(sessionsTrigger).toHaveAttribute("aria-expanded", "false");
  await expect.poll(async () => { const box = await sessionPanel.boundingBox(); return box.x + box.width; }).toBeLessThanOrEqual(72);
  await expect(page.locator(".workspace")).not.toHaveAttribute("inert", "");
});

test("navigates two directory levels by clicking children and can return to the parent", async ({ page }) => {
  const dialog = await openProject(page);
  const browser = dialog.getByRole("region", { name: "目录浏览器" });
  const before = (await fixture.state()).requests.filter((request) => request.operation === "listDirectories").length;
  await loadDirectoryThrough(dialog, browser.getByRole("navigation", { name: "当前目录" }).getByRole("button", { name: "work", exact: true }), "/work");
  await loadDirectoryThrough(dialog, browser.locator(".directory-list").getByRole("button", { name: /projects$/ }), "/work/projects");
  await expect(browser.locator(".directory-list").getByRole("button", { name: /demo$/ })).toBeVisible();
  await loadDirectoryThrough(dialog, browser.locator(".directory-list").getByRole("button", { name: /demo$/ }), "/work/projects/demo");
  await expect(browser.locator(".directory-list").getByRole("button", { name: /src$/ })).toBeVisible();
  await loadDirectoryThrough(dialog, browser.getByRole("button", { name: /上级/ }), "/work/projects");
  await expect(browser.locator(".directory-list").getByRole("button", { name: /demo$/ })).toBeVisible();

  const calls = (await fixture.state()).requests.filter((request) => request.operation === "listDirectories").slice(before).map((request) => request.payload.parentPath);
  expect(calls).toEqual(["/work", "/work/projects", "/work/projects/demo", "/work/projects"]);
});

test("creates a new Codex when the selected existing directory has no session candidates", async ({ page }) => {
  await chooseListedProject(page, "/work/projects/empty");
  await page.getByRole("button", { name: "继续" }).click();
  await expect(page.getByText("这个目录没有可导入的历史 Session，仍可新建 Codex。")).toBeVisible();
  await expect(page.getByRole("radio", { name: /新建空白 Codex/ })).toBeChecked();
  await page.getByLabel("标题（可选）").fill("Empty project Codex");
  await page.getByRole("button", { name: "新建并打开" }).click();
  await expect(page.getByRole("main").getByText("Empty project Codex", { exact: true })).toBeVisible();

  const state = await fixture.state();
  expect(lastRequest(state, "listSessionCandidates").payload.cwd).toBe("/work/projects/empty");
  expect(lastRequest(state, "createCodex").payload).toEqual({ cwd: "/work/projects/empty", title: "Empty project Codex", createDirectoryIfMissing: false });
});

test("imports a discovered ordinary session while retaining the explicit new-Codex choice", async ({ page }) => {
  await chooseListedProject(page, "/work/projects/import");
  await page.getByRole("button", { name: "继续" }).click();
  await expect(page.getByRole("radio", { name: /新建空白 Codex/ })).toBeVisible();
  await page.getByRole("radio", { name: /Recovered native session/ }).check();
  await page.getByRole("button", { name: "导入并打开" }).click();
  await expect(page.getByRole("main").getByText("Recovered native session", { exact: true })).toBeVisible();

  const state = await fixture.state();
  expect(lastRequest(state, "listSessionCandidates").payload.cwd).toBe("/work/projects/import");
  expect(lastRequest(state, "importSession").payload).toEqual({ sessionId: "native-session-7", source: "rollout" });
});

test("opens a managed candidate directly without importing or creating and still offers new", async ({ page }) => {
  const before = await fixture.state();
  await chooseListedProject(page, "/work/projects/managed");
  await page.getByRole("button", { name: "继续" }).click();
  await expect(page.getByRole("radio", { name: /新建空白 Codex/ })).toBeVisible();
  await page.getByRole("radio", { name: /Already managed session/ }).check();
  await page.getByRole("button", { name: "打开 Codex" }).click();
  await expect(page.getByRole("main").getByText("Beta approvals", { exact: true })).toBeVisible();

  const after = await fixture.state();
  expect(lastRequest(after, "listSessionCandidates").payload.cwd).toBe("/work/projects/managed");
  expect(after.requests.filter((request) => request.operation === "importSession")).toHaveLength(before.requests.filter((request) => request.operation === "importSession").length);
  expect(after.requests.filter((request) => request.operation === "createCodex")).toHaveLength(before.requests.filter((request) => request.operation === "createCodex").length);
});

test("confirms a missing typed directory before creating it exactly once", async ({ page }) => {
  const before = await fixture.state();
  const beforeCreates = before.requests.filter((request) => request.operation === "createCodex").length;
  await enterProjectPath(page, "/home/test/123");
  await page.getByRole("button", { name: "继续" }).click();
  await expect(page.getByRole("heading", { name: "创建这个目录？" })).toBeVisible();
  await expect(page.getByRole("dialog").getByText("/home/test/123", { exact: true })).toBeVisible();

  await page.getByRole("button", { name: "取消" }).click();
  await expect(page.getByLabel("手工输入项目目录")).toHaveValue("/home/test/123");
  expect((await fixture.state()).requests.filter((request) => request.operation === "createCodex")).toHaveLength(beforeCreates);

  await page.getByRole("button", { name: "继续" }).click();
  await page.getByLabel("标题（可选）").fill("Created missing path");
  await page.getByRole("button", { name: "创建目录并打开" }).click();
  await expect(page.getByRole("main").getByText("Created missing path", { exact: true })).toBeVisible();

  const after = await fixture.state();
  expect(after.requests.filter((request) => request.operation === "createCodex")).toHaveLength(beforeCreates + 1);
  expect(lastRequest(after, "createCodex").payload).toEqual({ cwd: "/home/test/123", title: "Created missing path", createDirectoryIfMissing: true });
});

test("shows an ordinary directory error without offering missing-directory creation", async ({ page }) => {
  const before = await fixture.state();
  await enterProjectPath(page, "/work/forbidden");
  await page.getByRole("button", { name: "继续" }).click();
  await expect(page.getByRole("alert").filter({ hasText: "directory is not accessible: /work/forbidden" })).toBeVisible();
  await expect(page.getByRole("heading", { name: "创建这个目录？" })).toHaveCount(0);
  expect((await fixture.state()).requests.filter((request) => request.operation === "createCodex")).toHaveLength(before.requests.filter((request) => request.operation === "createCodex").length);
});

test("browses Host-backed project files and keeps task context including filtered warnings usable", async ({ page }) => {
  const panel = page.locator(".context-panel");
  await expect(panel.getByRole("tab", { name: "项目文件" })).toBeVisible();
  await expect(panel.getByRole("tab", { name: "任务上下文" })).toHaveAttribute("aria-selected", "true");
  // The access event is the authoritative live source and must survive the
  // concurrent initial metadata/tree reads performed when the files tab mounts.
  await fixture.admin("workspace-access?codexId=codex-alpha&state=allowed");
  await panel.getByRole("tab", { name: "项目文件" }).click();
	await panel.getByRole("button", { name: "刷新" }).click();
  await expect(panel.getByText("README.md", { exact: true })).toBeVisible();
  await expect(panel.getByText("src", { exact: true })).toBeVisible();
  await expect(panel.getByText("可写入项目文件", { exact: true })).toBeVisible();
  await expect(panel.getByText("上传上限：32.0 KB；下载上限：32.0 KB", { exact: true })).toBeVisible();
  await expect.poll(async () => (await fixture.state()).requests.filter((request) => request.operation === "getWorkspace").length).toBeGreaterThan(0);
  await expect.poll(async () => (await fixture.state()).requests.filter((request) => request.operation === "listWorkspaceEntries").length).toBeGreaterThan(0);

  await panel.getByRole("tab", { name: "任务上下文" }).click();
  await expect(panel.getByRole("heading", { name: "工作目录" })).toBeVisible();
  await fixture.admin("emit-warning-noise");
  await expect(panel.getByText("Runtime restarted while processing the turn", { exact: false })).toHaveCount(1);
  await expect(panel.getByText("mcpServer/startupStatus/updated", { exact: false })).toHaveCount(0);
});

test("uses workspace read/write/upload/download with revision tokens and remains readable while agents run", async ({ page }) => {
  const panel = page.locator(".context-panel");
  await fixture.admin("workspace-access?codexId=codex-alpha&state=allowed");
  await panel.getByRole("tab", { name: "项目文件" }).click();
  await expect(panel.getByText("README.md", { exact: true })).toBeVisible();
  await panel.getByText("README.md", { exact: true }).click();
  const editorModal = page.getByRole("dialog", { name: "编辑 README.md" });
  await expect(editorModal).toBeVisible();
  const editor = editorModal.getByLabel("文件内容");
  await expect(editor).toHaveValue(/Alpha workspace/);
  await expect(editorModal.locator(".code-editor pre")).toHaveText("1\n2\n3\n4");
  await editor.fill("# Changed\n");
  await editorModal.getByRole("button", { name: "保存" }).click();
  await expect.poll(async () => lastRequest(await fixture.state(), "writeWorkspaceTextFile")?.payload).toMatchObject({ codexId: "codex-alpha", relativePath: "README.md", utf8Text: "# Changed\n", expectedRevision: "rev-readme-1", expectedQuiescenceToken: "q-2" });
  await editorModal.getByRole("button", { name: "关闭", exact: true }).click();
  page.once("dialog", (dialog) => dialog.accept());
  await panel.locator('input[type="file"]').setInputFiles({ name: "upload.txt", mimeType: "text/plain", buffer: Buffer.from("file") });
  await expect.poll(async () => lastRequest(await fixture.state(), "uploadWorkspaceEntry")?.payload).toMatchObject({ codexId: "codex-alpha", destinationPath: "upload.txt", kind: "WORKSPACE_UPLOAD_KIND_REGULAR_FILE", expectedQuiescenceToken: "q-3" });
	const regularUpload = lastRequest(await fixture.state(), "uploadWorkspaceEntry").payload;
	expect(regularUpload).not.toHaveProperty("condition");
	expect(regularUpload).not.toHaveProperty("expectedRevision");
  await panel.getByText("upload.txt", { exact: true }).click();
  const uploadedModal = page.getByRole("dialog", { name: "编辑 upload.txt" });
  await expect(uploadedModal.getByLabel("文件内容")).toHaveValue("file");
  await uploadedModal.getByRole("button", { name: "关闭", exact: true }).click();

  page.once("dialog", (dialog) => dialog.accept());
  await panel.locator('input[type="file"]').setInputFiles({ name: "archive.zip", mimeType: "application/zip", buffer: storedZip("nested/inside.txt", "inside ZIP\n") });
  await expect.poll(async () => lastRequest(await fixture.state(), "uploadWorkspaceEntry")?.payload).toMatchObject({ destinationPath: "archive.zip", kind: "WORKSPACE_UPLOAD_KIND_ZIP_DIRECTORY", expectedQuiescenceToken: "q-4" });
	const zipUpload = lastRequest(await fixture.state(), "uploadWorkspaceEntry").payload;
	expect(zipUpload).not.toHaveProperty("condition");
	expect(zipUpload).not.toHaveProperty("expectedRevision");
  await expect(panel.getByText("archive.zip", { exact: true })).toBeVisible();
  await panel.getByText("archive.zip", { exact: true }).click();
  await expect(panel.getByText("nested", { exact: true })).toBeVisible();
  await panel.getByText("nested", { exact: true }).click();
  await panel.getByText("inside.txt", { exact: true }).click();
  const zipEditor = page.getByRole("dialog", { name: "编辑 archive.zip/nested/inside.txt" });
  await expect(zipEditor.getByLabel("文件内容")).toHaveValue("inside ZIP\n");
  await zipEditor.getByRole("button", { name: "关闭", exact: true }).click();
  await panel.getByRole("button", { name: "上级" }).click();
  await panel.getByRole("button", { name: "上级" }).click();

  await fixture.admin("workspace-access?codexId=codex-alpha&state=busy");
  await expect(panel.getByText("当前为只读", { exact: true })).toBeVisible();
  await panel.getByText("README.md", { exact: true }).click();
  const readOnlyModal = page.getByRole("dialog", { name: "编辑 README.md" });
  await expect(readOnlyModal.getByLabel("文件内容")).toHaveAttribute("readonly", "");
  await expect(readOnlyModal.getByRole("button", { name: "保存" })).toBeDisabled();
  await readOnlyModal.getByRole("button", { name: "关闭", exact: true }).click();

  const beforeURL = page.url();
  const beforeConnects = (await fixture.state()).connectionsOpened;
  await page.getByRole("link", { name: "打开 README.md" }).click();
  const linkedModal = page.getByRole("dialog", { name: "编辑 README.md" });
  await expect(linkedModal).toBeVisible();
  await expect(linkedModal.getByLabel("文件内容")).toHaveValue("# Changed\n");
  expect(page.url()).toBe(beforeURL);
  expect((await fixture.state()).connectionsOpened).toBe(beforeConnects);
});

test("renders lease states, rejects busy unmanage, and StartTurn restores an unmanaged Codex", async ({ page }) => {
  const rail = page.getByRole("complementary", { name: "Codex 会话栏" });
  await fixture.admin("management?codexId=codex-alpha&state=expiring");
  const alpha = rail.locator(".session-entry").filter({ hasText: "Alpha workspace" });
  await expect(alpha.getByText("即将休眠", { exact: true })).toBeVisible();
  await expect(page.getByText("管理租约即将到期，Codex 将进入休眠", { exact: true })).toBeVisible();
  await expect(page.getByText("Management lease expires soon", { exact: true })).toHaveCount(0);
	const expiringDeadline = Number((await fixture.state()).codexes["codex-alpha"].managedUntilUnixMs);
	await fixture.admin("ping");
	await expect(alpha.getByText("已唤醒", { exact: true })).toBeVisible();
	await expect.poll(async () => Number((await fixture.state()).codexes["codex-alpha"].managedUntilUnixMs)).toBeGreaterThan(expiringDeadline);
  await alpha.click({ button: "right" });
  await page.locator(".session-context-menu").getByRole("button", { name: "休眠" }).click();
  await page.getByRole("dialog", { name: "休眠 Codex" }).getByRole("button", { name: "休眠" }).click();
  await expect(alpha.locator(".session-state")).toContainText("休眠");
  await page.getByLabel("任务内容").fill("restore management");
  await page.getByRole("button", { name: "发送" }).click();
  await expect(alpha.getByText("已唤醒", { exact: true })).toBeVisible();

  const beta = rail.locator(".session-entry").filter({ hasText: "Beta approvals" });
	await beta.locator(".session-row").click();
  await beta.click({ button: "right" });
  await page.locator(".session-context-menu").getByRole("button", { name: "休眠" }).click();
  await page.getByRole("dialog", { name: "休眠 Codex" }).getByRole("button", { name: "休眠" }).click();
  await expect(beta.getByRole("alert")).toContainText("active turn");
  await expect.poll(async () => lastRequest(await fixture.state(), "unmanageCodex")?.payload).toEqual({ codexId: "codex-beta" });
});

test("renames, sleeps, and forgets a Codex through the terminal watch and ListCodexes reconciliation", async ({ page }) => {
  const rail = page.getByRole("complementary", { name: "Codex 会话栏" });
  const alpha = rail.locator(".session-entry").filter({ hasText: "/work/alpha" });
  const beforeList = (await fixture.state()).requests.filter((request) => request.operation === "listCodexes").length;

  await alpha.click({ button: "right" });
  await page.locator(".session-context-menu").getByRole("button", { name: "重命名" }).click();
  const rename = page.getByRole("dialog", { name: "重命名 Codex" });
  await rename.getByLabel("标题").fill("Archived after rename");
  await rename.getByRole("button", { name: "保存标题" }).click();
  await expect(alpha.getByText("Archived after rename", { exact: true })).toBeVisible();
  await expect.poll(async () => lastRequest(await fixture.state(), "renameCodex")?.payload).toEqual({ codexId: "codex-alpha", title: "Archived after rename" });

  await alpha.click({ button: "right" });
  await page.locator(".session-context-menu").getByRole("button", { name: "休眠" }).click();
  const archive = page.getByRole("dialog", { name: "休眠 Codex" });
  await archive.getByRole("button", { name: "休眠" }).click();
  await expect(alpha.locator(".session-state")).toContainText("休眠");
  await expect.poll(async () => lastRequest(await fixture.state(), "unmanageCodex")?.payload).toEqual({ codexId: "codex-alpha" });

  await alpha.click({ button: "right" });
  await page.locator(".session-context-menu").getByRole("button", { name: "忘记记录" }).click();
  const forget = page.getByRole("dialog", { name: "忘记 Host 记录" });
  await expect(forget.getByText("不会删除 native session 或工作目录。", { exact: true })).toBeVisible();
  await forget.getByRole("button", { name: "忘记记录" }).click();
  await expect(rail.getByText("Archived after rename", { exact: true })).toHaveCount(0);
  await expect.poll(async () => lastRequest(await fixture.state(), "forgetCodex")?.payload).toEqual({ codexId: "codex-alpha" });
  await expect.poll(async () => (await fixture.state()).requests.filter((request) => request.operation === "listCodexes").length).toBeGreaterThan(beforeList);
  const state = await fixture.state();
  expect(state.codexes).not.toHaveProperty("codex-alpha");
  expect(state.forgottenWatches).toEqual(expect.arrayContaining([expect.objectContaining({ codexId: "codex-alpha" })]));
});

test("allows the first message while a newly created app-server thread has no materialized history", async ({ page }) => {
  await enterProjectPath(page, "/work/first-message");
  await page.getByRole("button", { name: "继续" }).click();
  await page.getByLabel("标题（可选）").fill("Unmaterialized thread");
  await page.getByRole("button", { name: "新建并打开" }).click();
  await expect(page.getByRole("main").getByText("Unmaterialized thread", { exact: true })).toBeVisible();
  await expect.poll(async () => (await fixture.state()).requests.filter((request) => request.operation === "listHistory" && request.payload.codexId === "codex-created").length).toBeGreaterThan(0);
  await page.waitForTimeout(100);
  await expect(page.getByRole("alert").filter({ hasText: "历史记录加载失败" })).toHaveCount(0);
  await expect(page.getByLabel("任务内容")).toBeEnabled();

  await page.getByLabel("任务内容").fill("First materializing message");
  await page.getByRole("button", { name: "发送" }).click();
  await expect(page.getByText("The new thread is now materialized.", { exact: true })).toBeVisible();
  await expect(page.getByText("First materializing message", { exact: true })).toBeVisible();
  await expect.poll(async () => (await fixture.state()).requests.filter((request) => request.operation === "listHistory" && request.payload.codexId === "codex-created").length).toBeGreaterThan(1);
});

test("still exposes unrelated ListHistory failures", async ({ page }) => {
  await page.getByText("Beta approvals", { exact: true }).click();
  await expect(page.getByRole("main").getByText("Beta approvals", { exact: true })).toBeVisible();
  await fixture.admin("history-error?codexId=codex-alpha&message=ordinary%20history%20failure");
  await page.getByText("Alpha workspace", { exact: true }).click();
  await expect(page.getByRole("alert").filter({ hasText: "历史记录加载失败：ordinary history failure" })).toBeVisible();
});

test("filters known noisy app-server warnings while preserving and deduplicating actionable warnings", async ({ page }) => {
  await fixture.admin("emit-warning-noise");
  const reminders = page.locator(".context-panel");

  await expect(reminders.getByText("unmapped app-server event item/custom/updated", { exact: false })).toHaveCount(1);
  await expect(reminders.getByText("Runtime restarted while processing the turn", { exact: false })).toHaveCount(1);
  await expect(reminders.getByText("mcpServer/startupStatus/updated", { exact: false })).toHaveCount(0);
  await expect(reminders.getByText("thread/goal/cleared", { exact: false })).toHaveCount(0);
  await expect(reminders.getByText(`{"server":"demo","status":"ready"}`, { exact: false })).toHaveCount(0);
  await expect(reminders.getByText(`{"threadId":"thread-codex-alpha"}`, { exact: false })).toHaveCount(0);
});

test("renders approvals from allowed decisions and submits every structured multi-question answer", async ({ page }) => {
  await page.getByText("Beta approvals", { exact: true }).click();
  await expect(page.getByText("需要你的批准")).toBeVisible();
  await expect(page.getByRole("button", { name: "允许一次" })).toBeVisible();
  await expect(page.getByRole("button", { name: "拒绝" })).toBeVisible();
  await expect(page.getByRole("button", { name: "本 Session 允许" })).toHaveCount(0);
  await page.getByRole("button", { name: "拒绝" }).click();

  await page.getByRole("radio", { name: /Docker/ }).check();
  await page.locator(".question-card textarea").fill("Use the cached image");
  await page.getByLabel("Unit").check();
  await page.getByLabel("Browser").check();
  await page.getByRole("button", { name: "提交回答" }).click();
  await expect(page.getByText("Codex 需要你的回答")).toHaveCount(0);

  const state = await fixture.state();
  expect(lastRequest(state, "respondApproval").payload).toMatchObject({ codexId: "codex-beta", approvalId: "approval-7", decision: "APPROVAL_DECISION_DENY" });
  expect(lastRequest(state, "respondUserInput").payload.answers).toEqual([
    { questionId: "environment", selectedOptionIds: ["docker"], freeFormText: "Use the cached image" },
    { questionId: "tests", selectedOptionIds: ["unit", "browser"], freeFormText: "" },
  ]);
});

test("applies all eight event variants, exposes live warning/completeness, and interrupts the active turn", async ({ page }) => {
  await page.getByLabel("任务内容").fill("Stream a complete event sequence");
  await page.getByRole("button", { name: "发送" }).click();
  await expect(page.getByText("Streaming answer complete")).toBeVisible();
  await expect(page.getByText("Live output was truncated")).toBeVisible();
  await expect(page.getByRole("main").locator(".completeness-notice").filter({ hasText: "live output clipped" }).first()).toBeVisible();
  const composerStop = page.locator(".composer").getByRole("button", { name: /停止/ });
  await expect(composerStop).toBeVisible();
  await fixture.admin("fail-next?operation=interruptTurn");
  await composerStop.click();
  await expect(page.getByRole("alert").filter({ hasText: "停止失败：fixture rejected interruptTurn" })).toBeVisible();
  await composerStop.click();
  await expect(page.getByLabel("任务内容")).toBeEnabled();

  const state = await fixture.state();
  expect(lastRequest(state, "startTurn").payload.input).toEqual([{ text: { text: "Stream a complete event sequence" } }]);
  expect(lastRequest(state, "interruptTurn").payload).toMatchObject({ codexId: "codex-alpha", turnId: "turn-live" });
});

test("compacts completed process steps without hiding exceptional work and uses the Composer as the running stop control", async ({ page }) => {
  await page.getByLabel("任务内容").fill("Process presentation fixture");
  await page.getByRole("button", { name: "发送" }).click();
  const processCard = page.locator(".activity-card").filter({ hasText: "process-1" });
  await expect(processCard).toBeVisible();
  const first = page.getByRole("button", { name: /bash -lc echo process-1/ });
  const middleTool = page.getByRole("button", { name: /process_tool_2/ });
  const middleCommand = page.getByRole("button", { name: /bash -lc echo process-3/ });
  const middleToolFour = page.getByRole("button", { name: /process_tool_4/ });
  const last = page.getByRole("button", { name: /bash -lc echo process-5/ });
  const running = page.getByRole("button", { name: /bash -lc echo still-running/ });
  const failed = page.getByRole("button", { name: /failed_process_tool/ });
  const finalHeading = page.getByRole("heading", { name: "Final process answer" });

  await expect(first).toBeVisible();
  await expect(last).toBeVisible();
  await expect(first).toHaveAttribute("aria-expanded", "false");
  await expect(last).toHaveAttribute("aria-expanded", "false");
  await expect(middleTool).toBeHidden();
  await expect(middleCommand).toBeHidden();
  await expect(middleToolFour).toBeHidden();
  const folded = page.getByRole("button", { name: /已折叠\s*3\s*个步骤/ });
  await expect(folded).toBeVisible();
  await expect(running).toHaveAttribute("aria-expanded", "true");
  await expect(failed).toHaveAttribute("aria-expanded", "true");
  await expect(page.getByText("running output remains visible", { exact: true })).toBeVisible();
  await expect(page.getByText("failed tool diagnostic", { exact: true })).toBeVisible();

  const fileCard = page.locator(".file-activity").filter({ hasText: "src/process-demo.js" });
  await expect(fileCard).toBeVisible();
  await expect(page.getByText("src/process-demo.js", { exact: true })).toBeVisible();
  await expect(page.getByText("@@ process demo @@", { exact: false })).toBeHidden();
  const diffToggle = fileCard.getByRole("button", { name: /文件差异/ });
  await expect(diffToggle).toHaveAttribute("aria-expanded", "false");
  await diffToggle.click();
  await expect(page.getByText("@@ process demo @@", { exact: false })).toBeVisible();

  await expect(finalHeading).toBeVisible();
  await expect(page.getByRole("link", { name: "details" })).toHaveAttribute("href", "https://example.com/process");
  const [processBox, finalBox] = await Promise.all([processCard.boundingBox(), finalHeading.boundingBox()]);
  expect(finalBox.y).toBeGreaterThan(processBox.y + processBox.height - 4);
  await folded.click();
  await expect(middleTool).toBeVisible();
  await expect(middleCommand).toBeVisible();
  await expect(middleToolFour).toBeVisible();
  await expect(middleTool).toHaveAttribute("aria-expanded", "false");
  await expect(middleCommand).toHaveAttribute("aria-expanded", "false");
  await expect(finalHeading).toBeVisible();

  const composer = page.locator(".composer");
  const stop = composer.getByRole("button", { name: /停止/ });
  await expect(stop).toBeVisible();
  await stop.click();
  await expect.poll(async () => lastRequest(await fixture.state(), "interruptTurn")?.payload?.turnId).toBe("turn-process");
  await expect(composer.getByRole("button", { name: "发送" })).toBeVisible();
  await expect(page.getByLabel("任务内容")).toBeEnabled();
  await expect(fileCard).toBeVisible();
});

test("keeps the draft and replays events produced during a transient disconnect through RESUMED", async ({ page }) => {
  await page.getByLabel("任务内容").fill("draft survives reconnect");
  const before = await fixture.state();
  const beforeCursor = String(before.heads["codex-alpha"]);
  const beforeRestore = before.requests.filter((request) => request.operation === "getHost").length;
  await fixture.admin("disconnect");
  await fixture.admin("emit-offline?codexId=codex-alpha&message=Offline%20event%20was%20replayed");
  await expect.poll(async () => (await fixture.state()).connectionsOpened).toBeGreaterThan(before.connectionsOpened);
  await expect.poll(async () => (await fixture.state()).requests.filter((request) => request.operation === "getHost").length).toBeGreaterThan(beforeRestore);
  await expect(page.getByLabel("任务内容")).toHaveValue("draft survives reconnect");
  const recoveryState = await fixture.state();
  const resumed = recoveryState.watchLog.filter((entry) => entry.codexId === "codex-alpha" && entry.mode === "WATCH_MODE_RESUMED").at(-1);
  expect(resumed, JSON.stringify(recoveryState.watchLog)).toMatchObject({ afterEventSeq: beforeCursor });
  expect(resumed.replayedEvents).toBeGreaterThanOrEqual(1);
  await expect(page.getByText("Offline event was replayed")).toBeVisible();
  const state = recoveryState;
  expect(state.watchLog, JSON.stringify(state.watchLog)).toContainEqual(expect.objectContaining({ codexId: "codex-alpha", mode: "WATCH_MODE_RESUMED", afterEventSeq: beforeCursor }));
});

test("retains a terminal live turn throughout delayed history reconciliation and deduplicates the returned turn", async ({ page }) => {
  await startHistoryHandoff(page, "include", 1200);
  for (let sample = 0; sample < 8; sample += 1) {
    await expectRetainedTerminalTurn(page);
    await page.waitForTimeout(50);
  }
  await expect(page.getByText("Final agent message from thin history", { exact: true })).toBeVisible();
  await expectRetainedTerminalTurn(page, { historyFinal: true });

  const beforeSecondState = await fixture.state();
  const beforeSecond = beforeSecondState.requests.filter((request) => request.operation === "listHistory" && request.payload.codexId === "codex-alpha").length;
  const beforeSecondReply = beforeSecondState.historyReplies?.["codex-alpha"] || 0;
  await page.getByRole("navigation", { name: "Codex 会话" }).getByText("Beta approvals", { exact: true }).click();
  await expect(page.getByRole("main").getByText("Beta approvals", { exact: true })).toBeVisible();
  await page.getByRole("navigation", { name: "Codex 会话" }).getByText("Alpha workspace", { exact: true }).click();
  await expect.poll(async () => (await fixture.state()).requests.filter((request) => request.operation === "listHistory" && request.payload.codexId === "codex-alpha").length).toBeGreaterThan(beforeSecond);
  await expect.poll(async () => (await fixture.state()).historyReplies?.["codex-alpha"] || 0).toBeGreaterThan(beforeSecondReply);
  await expectRetainedTerminalTurn(page, { historyFinal: true });
});

test("retains a terminal live turn when refreshed history temporarily omits it", async ({ page }) => {
  await startHistoryHandoff(page, "omit", 250);
  await page.waitForTimeout(400);
  await expectRetainedTerminalTurn(page, { historyFinal: false });
  await expect(page.getByRole("alert").filter({ hasText: "历史记录加载失败" })).toHaveCount(0);
});

test("retains a terminal live turn when refreshed history fails", async ({ page }) => {
  await startHistoryHandoff(page, "error", 250);
  await expect(page.getByRole("alert").filter({ hasText: "历史记录加载失败：fixture history handoff failed" })).toBeVisible();
  await expectRetainedTerminalTurn(page, { historyFinal: false });
});

test("keeps approval and user-input requests actionable when their RPCs fail visibly", async ({ page }) => {
  await page.getByText("Beta approvals", { exact: true }).click();
  await fixture.admin("fail-next?operation=respondApproval");
  await page.getByRole("button", { name: "拒绝" }).click();
  await expect(page.getByRole("alert").filter({ hasText: "fixture rejected respondApproval" })).toBeVisible();
  await expect(page.getByText("需要你的批准")).toBeVisible();

  await page.getByRole("radio", { name: /Docker/ }).check();
  await page.getByRole("checkbox", { name: "Browser" }).check();
  await fixture.admin("fail-next?operation=respondUserInput");
  await page.getByRole("button", { name: "提交回答" }).click();
  await expect(page.getByRole("alert").filter({ hasText: "fixture rejected respondUserInput" })).toBeVisible();
  await expect(page.getByText("Codex 需要你的回答")).toBeVisible();
  await expect(page.getByText("Browser Fake Host")).toBeVisible();
});

test("uses RESET after Host restart and recovers from a malformed frame", async ({ page }) => {
  const before = await fixture.state();
  await fixture.admin("restart");
  await expect.poll(async () => (await fixture.state()).connectionsOpened).toBeGreaterThan(before.connectionsOpened);
  await expect.poll(async () => (await fixture.state()).watchLog.some((entry) => entry.reason === "WATCH_RESET_REASON_HOST_RESTARTED")).toBeTruthy();
  await expect(page.getByRole("main").getByText("Alpha workspace", { exact: true })).toBeVisible();

  const restarted = await fixture.state();
  await fixture.admin("malformed");
  await expect.poll(async () => (await fixture.state()).connectionsOpened).toBeGreaterThan(restarted.connectionsOpened);
  await expect(page.getByText("Browser Fake Host")).toBeVisible();
});

test("shows an RPC error in its owning dialog without corrupting the connected workspace", async ({ page }) => {
  await fixture.admin("fail-next?operation=listDirectories");
  await openProject(page);
  await expect(page.getByText("fixture rejected listDirectories")).toBeVisible();
  await expect(page.getByText("Browser Fake Host")).toBeVisible();
});
