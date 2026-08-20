import { test, expect } from "@playwright/test";
import { collectBrowserIssues, connect, lastRequest, startFixture } from "./harness.mjs";

let fixture;
let browserIssues;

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
  await expect(page.getByText("Inspect the browser client")).toBeVisible();
  await expect(page.getByText("The browser client is ready.")).toBeVisible();
  await expect(page.getByRole("main").getByText("history page bounded", { exact: true })).toBeVisible();
  await expect(page.getByRole("main").getByText("turn history clipped", { exact: true })).toBeVisible();
  await expect(page.getByRole("main").getByText("item history partial", { exact: true })).toBeVisible();
  await expect(page.getByRole("button", { name: /分析摘要/ })).toBeVisible();
  await expect(page.getByText("Connect to Host")).toBeVisible();
  await expect(page.getByRole("button", { name: /go test \.\/\.\.\./ })).toBeVisible();
  await expect(page.getByRole("button", { name: /read_file/ })).toBeVisible();
  await expect(page.getByRole("button", { name: /文件修改/ })).toBeVisible();
  await page.getByRole("button", { name: /go test \.\/\.\.\./ }).click();
  await expect(page.getByText("ok all packages")).toBeVisible();
  await expect(page.getByText("web/src/App.jsx")).toBeVisible();

  await expect.poll(async () => (await fixture.state()).watchLog.filter((entry) => entry.codexId === "codex-beta").length).toBeGreaterThan(0);
  const state = await fixture.state();
  expect(state.clientHello[0]).toMatchObject({ clientName: "codex-remote-web", protocolVersion: { major: 1, minor: 0 } });
  await expect.poll(async () => (await fixture.state()).pongs).toBeGreaterThan(0);
  expect(state.watchLog.filter((entry) => entry.codexId === "codex-alpha" && entry.mode === "WATCH_MODE_RESET")).toHaveLength(1);
  expect(state.watchLog.some((entry) => entry.codexId === "codex-beta" && entry.mode === "WATCH_MODE_RESET")).toBeTruthy();
  for (const connectionId of new Set(state.watchLog.map((entry) => entry.connectionId))) {
    const generation = state.watchLog.filter((entry) => entry.connectionId === connectionId);
    expect(new Set(generation.map((entry) => entry.codexId)).size, JSON.stringify(generation)).toBe(generation.length);
  }
});

test("browses directories, creates a Codex, discovers a native session, and imports it", async ({ page }) => {
  await page.getByRole("button", { name: "新建 Codex" }).click();
  await page.getByLabel("工作目录").fill("/work");
  await page.getByRole("button", { name: "浏览" }).click();
  await page.getByRole("button", { name: "new-project" }).click();
  await page.getByLabel("标题（可选）").fill("Browser-created project");
  await page.getByLabel("目录不存在时自动创建").check();
  await page.getByRole("button", { name: "创建并打开" }).click();
  await expect(page.getByRole("main").getByText("Browser-created project", { exact: true })).toBeVisible();

  let state = await fixture.state();
  expect(lastRequest(state, "createCodex").payload).toEqual({ cwd: "/work/new-project", title: "Browser-created project", createDirectoryIfMissing: true });

  await page.getByRole("button", { name: "导入 Session" }).click();
  await page.getByLabel("项目目录").fill("/work/import");
  await page.getByRole("button", { name: "查找" }).click();
  await expect(page.getByText("Recovered native session", { exact: true })).toBeVisible();
  await page.getByText("Recovered native session", { exact: true }).click();
  await page.getByRole("button", { name: "导入并打开" }).click();
  await expect(page.getByRole("main").getByText("Recovered native session", { exact: true })).toBeVisible();

  state = await fixture.state();
  expect(lastRequest(state, "listSessionCandidates").payload.cwd).toBe("/work/import");
  expect(lastRequest(state, "importSession").payload).toEqual({ sessionId: "native-session-7", source: "rollout" });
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
  await expect(page.getByRole("button", { name: /停止/ })).toBeVisible();
  await fixture.admin("fail-next?operation=interruptTurn");
  await page.getByRole("button", { name: /停止/ }).click();
  await expect(page.getByRole("alert").filter({ hasText: "停止失败：fixture rejected interruptTurn" })).toBeVisible();
  await page.getByRole("button", { name: /停止/ }).click();
  await expect(page.getByLabel("任务内容")).toBeEnabled();

  const state = await fixture.state();
  expect(lastRequest(state, "startTurn").payload.input).toEqual([{ text: { text: "Stream a complete event sequence" } }]);
  expect(lastRequest(state, "interruptTurn").payload).toMatchObject({ codexId: "codex-alpha", turnId: "turn-live" });
});

test("keeps the draft and replays events produced during a transient disconnect through RESUMED", async ({ page }) => {
  await page.getByLabel("任务内容").fill("draft survives reconnect");
  const before = await fixture.state();
  const beforeRestore = before.requests.filter((request) => request.operation === "getHost").length;
  await fixture.admin("disconnect");
  await fixture.admin("emit-offline?codexId=codex-alpha&message=Offline%20event%20was%20replayed");
  await expect.poll(async () => (await fixture.state()).connectionsOpened).toBeGreaterThan(before.connectionsOpened);
  await expect.poll(async () => (await fixture.state()).requests.filter((request) => request.operation === "getHost").length).toBeGreaterThan(beforeRestore);
  await expect(page.getByLabel("任务内容")).toHaveValue("draft survives reconnect");
  await expect(page.getByText("Offline event was replayed")).toBeVisible();
  const state = await fixture.state();
  expect(state.watchLog, JSON.stringify(state.watchLog)).toContainEqual(expect.objectContaining({ codexId: "codex-alpha", mode: "WATCH_MODE_RESUMED", afterEventSeq: "0", replayedEvents: 1 }));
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
  await page.getByRole("button", { name: "新建 Codex" }).click();
  await page.getByLabel("工作目录").fill("/work");
  await page.getByRole("button", { name: "浏览" }).click();
  await expect(page.getByText("fixture rejected listDirectories")).toBeVisible();
  await expect(page.getByText("Browser Fake Host")).toBeVisible();
});
