import { test, expect } from "@playwright/test";
import { readFile } from "node:fs/promises";
import { collectBrowserIssues, connect, startRealHostHarness } from "./harness.mjs";

const full = process.env.CODEX_REMOTE_INTEGRATION_FULL === "1";

let harness;
let issues;
let serverHello;
let receivedFrames;

function observeServerHello(page) {
  page.on("websocket", (socket) => socket.on("framereceived", ({ payload }) => {
    try {
      const frame = JSON.parse(payload);
      receivedFrames.push(frame);
      if (frame.serverHello) serverHello = frame.serverHello;
    } catch { /* Browser console/page errors are collected separately. */ }
  }));
}

function workspaceLimits(capabilities) {
  const workspace = capabilities?.workspace;
  const fields = ["maxTextFileBytes", "maxInlineUploadBytes", "maxInlineDownloadBytes", "maxArchiveExpandedBytes", "maxArchiveEntryCount"];
  return { workspace, missing: fields.filter((field) => {
    const value = Number(workspace?.[field]);
    return !Number.isFinite(value) || value <= 0;
  }) };
}

function codexIdOf(codex) { return codex?.codexId || codex?.codex_id; }
function managementStateOf(codex) { return String(codex?.managementState || codex?.management_state || ""); }

async function selectCodex(page, codexId) {
  const rows = page.locator(".session-entry");
  for (let index = 0; index < await rows.count(); index += 1) {
    const row = rows.nth(index);
    await row.locator(".session-row").click();
    const id = page.locator(".id-code");
    await expect(id).toBeVisible();
    if (await id.textContent() === codexId) return row;
  }
  throw new Error(`CODEX_REMOTE_INTEGRATION_CODEX_ID=${codexId} was not returned by ListCodexes`);
}

function storedZip(name, text) {
  const content = Buffer.from(text); const filename = Buffer.from(name);
  const crc32 = (bytes) => { let value = 0xffffffff; for (const byte of bytes) { value ^= byte; for (let bit = 0; bit < 8; bit += 1) value = (value >>> 1) ^ (0xedb88320 & -(value & 1)); } return (value ^ 0xffffffff) >>> 0; };
  const crc = crc32(content); const local = Buffer.alloc(30); local.writeUInt32LE(0x04034b50, 0); local.writeUInt16LE(20, 4); local.writeUInt32LE(crc, 14); local.writeUInt32LE(content.length, 18); local.writeUInt32LE(content.length, 22); local.writeUInt16LE(filename.length, 26);
  const central = Buffer.alloc(46); central.writeUInt32LE(0x02014b50, 0); central.writeUInt16LE(20, 4); central.writeUInt16LE(20, 6); central.writeUInt32LE(crc, 16); central.writeUInt32LE(content.length, 20); central.writeUInt32LE(content.length, 24); central.writeUInt16LE(filename.length, 28); central.writeUInt32LE(0, 42);
  const offset = local.length + filename.length + content.length; const end = Buffer.alloc(22); end.writeUInt32LE(0x06054b50, 0); end.writeUInt16LE(1, 8); end.writeUInt16LE(1, 10); end.writeUInt32LE(central.length + filename.length, 12); end.writeUInt32LE(offset, 16);
  return Buffer.concat([local, filename, content, central, filename, end]);
}

async function filesTab(page) {
  await page.getByRole("tab", { name: "项目文件" }).click();
  await expect(page.locator(".file-toolbar")).toBeVisible();
}

test.beforeEach(async ({ page }) => {
  issues = collectBrowserIssues(page); serverHello = undefined; receivedFrames = []; observeServerHello(page);
  harness = await startRealHostHarness();
  await connect(page, harness);
});

test.afterEach(async ({}, testInfo) => {
  let browserIssueError;
  try {
    expect(issues, "unexpected browser console error or pageerror").toEqual([]);
  } catch (error) {
    browserIssueError = error;
  } finally {
    const status = testInfo.status;
    const outcome = browserIssueError ? "FAIL" : status === "skipped" ? "SKIP" : status === "passed" ? "PASS" : "FAIL";
    await harness?.record?.("suite-result", {
      status: outcome,
      assertionSummary: outcome === "PASS" ? "all scoped assertions passed" : outcome === "SKIP" ? "gated full coverage not enabled" : "assertion failed; inspect Playwright output",
    });
    await harness?.stop();
  }
  if (browserIssueError) throw browserIssueError;
});

test("read-only smoke connects to a v1.1 Host, observes two sessions and survives reload", async ({ page }) => {
  await expect(page.getByRole("button", { name: "断开" })).toBeVisible();
  await expect.poll(() => serverHello?.protocolVersion?.major ?? serverHello?.protocol_version?.major).toBe(1);
  await expect.poll(() => serverHello?.protocolVersion?.minor ?? serverHello?.protocol_version?.minor).toBe(1);
  expect(serverHello.runtime?.status).toBe("RUNTIME_STATUS_READY");
  await expect.poll(() => receivedFrames.some((frame) => {
    const host = frame.response?.getHost?.host;
    return host?.status === "HOST_STATUS_READY" && host?.runtime?.status === "RUNTIME_STATUS_READY";
  })).toBeTruthy();
  const sessions = page.locator(".session-entry");
  await expect.poll(() => sessions.count()).toBeGreaterThanOrEqual(2);
  await sessions.nth(0).locator(".session-row").click();
  await expect(page.locator(".conversation-scroll")).toBeVisible();
  const firstId = await page.locator(".id-code").textContent();
  await expect.poll(() => receivedFrames.some((frame) => frame.response?.listHistory?.history?.codexId === firstId)).toBeTruthy();
  await sessions.nth(1).locator(".session-row").click();
  await expect(page.locator(".conversation-scroll")).toBeVisible();
  const secondId = await page.locator(".id-code").textContent();
  await expect.poll(() => receivedFrames.some((frame) => frame.response?.listHistory?.history?.codexId === secondId)).toBeTruthy();

  await page.reload();
  await page.getByLabel("Host WebSocket 地址").fill(harness.wsURL);
  await page.getByRole("button", { name: "连接 Host" }).click();
  await expect(page.getByRole("button", { name: "断开" })).toBeVisible();
  await expect.poll(() => page.locator(".session-entry").count()).toBeGreaterThanOrEqual(2);
});

test("explicit full workspace path exercises the real Host without starting work", async ({ page }) => {
  test.skip(!full, "set CODEX_REMOTE_INTEGRATION_FULL=1 to permit workspace mutations");
  const codexId = process.env.CODEX_REMOTE_INTEGRATION_CODEX_ID;
  const workspace = process.env.CODEX_REMOTE_INTEGRATION_TEST_WORKSPACE;
  const missing = [
    !codexId && "CODEX_REMOTE_INTEGRATION_CODEX_ID",
    !workspace && "CODEX_REMOTE_INTEGRATION_TEST_WORKSPACE",
  ].filter(Boolean);
  if (missing.length) throw new Error(`full Web integration requires explicit ${missing.join(" and ")}; it never creates a Codex or starts a turn`);
  const helloLimits = workspaceLimits(serverHello?.capabilities);
  const getHost = receivedFrames.map((frame) => frame.response?.getHost).find(Boolean);
  const hostLimits = workspaceLimits(getHost?.capabilities);
  if (!helloLimits.workspace || !hostLimits.workspace || helloLimits.missing.length || hostLimits.missing.length) {
    throw new Error(`full Web integration requires workspace capability with five nonzero limits in ServerHello and GetHost; ServerHello missing=${helloLimits.missing.join(",") || "workspace"}; GetHost missing=${hostLimits.missing.join(",") || "workspace"}`);
  }

  const selected = await selectCodex(page, codexId);
  await expect(selected).toContainText(workspace);
  await filesTab(page);
  await expect(page.getByText("可写入项目文件")).toBeVisible();

  const marker = `web-integration-${Date.now()}.txt`;
  const source = "first browser write\n";
  const fileInput = page.locator('input[type="file"]');
  await fileInput.setInputFiles({ name: marker, mimeType: "text/plain", buffer: Buffer.from(source) });
  await expect(page.getByRole("button", { name: marker })).toBeVisible();
  const download = page.waitForEvent("download");
  await page.getByRole("button", { name: `下载 ${marker}` }).click();
  const downloaded = await download;
  expect(downloaded.suggestedFilename()).toBe(marker);
  expect(await readFile(await downloaded.path())).toEqual(Buffer.from(source));
  await page.getByRole("button", { name: marker }).click();
  const editor = page.getByLabel("文件内容");
  await expect(editor).toHaveValue(source);
  const updated = "second browser write\n";
  await editor.fill(updated);
  await page.getByRole("button", { name: "保存" }).click();
  await page.getByRole("button", { name: "← 文件列表" }).click();
  await page.getByRole("button", { name: marker }).click();
  await expect(editor).toHaveValue(updated);
  await page.getByRole("button", { name: "← 文件列表" }).click();

  const archive = `web-integration-${Date.now()}.zip`;
  await fileInput.setInputFiles({ name: archive, mimeType: "application/zip", buffer: storedZip("inside.txt", "archive browser read\n") });
  await expect(page.getByRole("button", { name: archive })).toBeVisible();
  await page.getByRole("button", { name: archive }).click();
  await expect(page.getByRole("button", { name: "inside.txt" })).toBeVisible();

  const listed = [...receivedFrames].reverse().map((frame) => frame.response?.listCodexes?.codexes).find(Array.isArray);
  if (!listed) throw new Error("full Web integration requires a captured ListCodexes response to select the prearranged busy Codex");
  const busyCodex = listed.find((codex) => /RUNNING|APPROVAL|INPUT|INTERRUPTING/.test(String(codex.status || "")));
  if (!busyCodex) throw new Error("full Web integration requires an already-active managed Codex to verify workspace read-only state; ListCodexes had no busy Codex");
  if (managementStateOf(busyCodex) !== "MANAGEMENT_STATE_MANAGED") throw new Error(`full Web integration busy Codex must be managed; ListCodexes reported ${managementStateOf(busyCodex) || "no management state"}`);
  const frameStart = receivedFrames.length;
  await selectCodex(page, codexIdOf(busyCodex));
  const busyCodexId = codexIdOf(busyCodex);
  await filesTab(page);
  let busyWorkspace;
  await expect.poll(() => {
    busyWorkspace = receivedFrames.slice(frameStart).map((frame) => frame.response?.getWorkspace).find((result) => result?.codexId === busyCodexId);
    return Boolean(busyWorkspace);
  }).toBeTruthy();
  const access = busyWorkspace.accessState || busyWorkspace.access_state || {};
  expect(String(access.mutationStatus || access.mutation_status || "")).not.toBe("WORKSPACE_MUTATION_STATUS_ALLOWED");
  expect(Number(access.activeAgentCount || access.active_agent_count || 0)).toBeGreaterThan(0);
  await expect(page.getByText("当前为只读")).toBeVisible();
  await expect(page.locator('input[type="file"]')).toBeDisabled();
});
