import React from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { describe, expect, it, vi } from "vitest";
import { PendingRequests, performRequestAction } from "./Requests.jsx";
import { Timeline } from "./Timeline.jsx";
import ContextPanel, { CompletenessNotice, ProjectFiles } from "./ContextPanel.jsx";
import SessionRail, { isOutsideSessionMenu, runSessionMenuAction } from "./SessionRail.jsx";
import App, { TailnetStatus } from "../App.jsx";

describe("Codex timeline", () => {
  it("renders all structured item types without a terminal-oriented UI", () => {
    const turn = {
      turnId: "turn-1",
      status: "TURN_STATUS_COMPLETED",
      items: [
        { itemId: "u", userMessage: { input: [{ text: { text: "修复失败的测试" } }] } },
        { itemId: "a", agentMessage: { text: "已经找到问题。" } },
        { itemId: "r", reasoningSummary: { text: "检查调用链" } },
        { itemId: "p", plan: { steps: [{ text: "运行测试", status: "completed" }] } },
        { itemId: "c", command: { argv: ["go", "test", "./..."], output: "ok", hasExitCode: true, exitCode: 0 } },
        { itemId: "t", tool: { toolName: "read_file", summary: "读取文件" } },
        { itemId: "f", fileChange: { changes: [{ path: "main.go", kind: "FILE_CHANGE_KIND_MODIFIED" }], unifiedDiff: "+fixed" } },
      ],
    };
    const html = renderToStaticMarkup(<Timeline history={{ turns: [turn] }} />);
    expect(html).toContain("修复失败的测试");
    expect(html).toContain("已经找到问题");
    expect(html).toContain("分析摘要");
    expect(html).toContain("运行测试");
    expect(html).toContain("go test ./...");
    expect(html).toContain("read_file");
    expect(html).toContain("main.go");
  });

  it("renders approval and structured user questions inline", () => {
    const html = renderToStaticMarkup(<PendingRequests requests={[
      { approval: { approvalId: "a1", title: "执行测试", command: ["go", "test"], allowedDecisions: ["APPROVAL_DECISION_ALLOW", "APPROVAL_DECISION_DENY"] } },
      { userInput: { userInputRequestId: "q1", questions: [{ questionId: "environment", header: "运行环境", prompt: "选择环境", options: [{ optionId: "local", label: "本机" }], allowsFreeForm: true }] } },
    ]} onApproval={() => {}} onUserInput={() => {}} />);
    expect(html).toContain("需要你的批准");
    expect(html).toContain("允许一次");
    expect(html).toContain("拒绝");
    expect(html).toContain("Codex 需要你的回答");
    expect(html).toContain("本机");
    expect(html).toContain("其他回答");
  });

  it("renders the usable three-panel workspace from controller state", () => {
    const state = {
      connection: { status: "connected", hostInfo: { name: "devbox" } },
      codexes: [{ codexId: "codex-1", title: "Project A", cwd: "/src/project-a", status: "CODEX_STATUS_IDLE" }],
      selectedCodexId: "codex-1",
      viewsByCodex: { "codex-1": { codex: { codexId: "codex-1", title: "Project A", cwd: "/src/project-a", status: "CODEX_STATUS_IDLE" }, pendingRequests: [] } },
      historyByCodex: { "codex-1": { turns: [] } }, draftsByCodex: {},
    };
    const controller = new Proxy({ subscribe: () => () => {}, getState: () => state }, { get(target, key) { return target[key] || (() => Promise.resolve()); } });
    const html = renderToStaticMarkup(<App controller={controller} />);
    expect(html).toContain("Codex Remote");
    expect(html).toContain("Project A");
    expect(html).toContain("打开项目");
    expect(html).not.toContain("导入 Session");
    expect(html).toContain("描述你希望 Codex 完成的任务");
    expect(html).toContain("任务上下文");
  });

  it("shows an explicit Tailnet login action while Host connection waits", () => {
    const html = renderToStaticMarkup(<TailnetStatus connection={{ tailnetState: "NeedsLogin", loginURL: "https://login.tailscale.test/a" }} onLogin={() => {}} />);
    expect(html).toContain("需要登录 Tailscale");
    expect(html).toContain("打开 Tailscale 登录");
    expect(html).toContain("完成登录后");
  });

  it("surfaces incomplete and clipped output with the original reason", () => {
    const html = renderToStaticMarkup(<CompletenessNotice completeness={{ incomplete: true, truncated: true, reason: "live output clipped" }} />);
    expect(html).toContain("内容不完整");
    expect(html).toContain("输出已截断");
    expect(html).toContain("live output clipped");
  });

  it("hides only known unmapped-event noise and deduplicates visible warnings", () => {
    const html = renderToStaticMarkup(<ContextPanel view={{ codex: {
      codexId: "c", cwd: "/src/c", status: "CODEX_STATUS_IDLE",
      warnings: [
        { code: "WARNING_CODE_UNSPECIFIED", message: "unmapped app-server event mcpServer/startupStatus/updated: starting" },
        { code: "WARNING_CODE_UNSPECIFIED", message: "UNMAPPED APP-SERVER EVENT THREAD/GOAL/CLEARED: done" },
        { code: "WARNING_CODE_UNSPECIFIED", message: "unmapped app-server event thread/name/updated: visible-unmapped" },
        { code: "WARNING_CODE_RUNTIME_RESTARTED", message: "runtime-restarted-visible" },
        { code: "WARNING_CODE_RUNTIME_RESTARTED", message: "runtime-restarted-visible" },
      ],
    } }} />);
    expect(html).not.toContain("startupStatus/updated");
    expect(html).not.toContain("THREAD/GOAL/CLEARED");
    expect(html).toContain("visible-unmapped");
    expect(html.match(/runtime-restarted-visible/g)).toHaveLength(1);
  });

  it("renders actual project-file controls and keeps writes gated by access state", () => {
    const html = renderToStaticMarkup(<ProjectFiles controller={{}} codexId="c" workspace={{
      directoriesByPath: { "": { entries: [{ relativePath: "src", kind: "WORKSPACE_ENTRY_KIND_DIRECTORY" }, { relativePath: "README.md", sizeBytes: "12", mtimeUnixMs: "1780000000000" }] } },
      accessState: { state: "WORKSPACE_ACCESS_STATE_BLOCKED", activeAgentCount: 2, reason: "任务仍在运行" },
    }} capabilities={{ maxInlineUploadBytes: "1024" }} />);
    expect(html).toContain("README.md");
    expect(html).toContain("上传文件/ZIP");
    expect(html).toContain("无条件创建或完整替换同名普通文件");
    expect(html).toContain("ZIP 会完整替换目标目录");
    expect(html).toContain("当前为只读");
    expect(html).toContain("活跃 agent：2");
  });

  it("does not invent workspace actions when Host did not advertise workspace capability", () => {
    const html = renderToStaticMarkup(<ProjectFiles controller={{
      getWorkspace: () => { throw new Error("must not call"); }, listWorkspaceEntries: () => { throw new Error("must not call"); },
    }} codexId="c" workspace={{}} />);
    expect(html).toContain("未声明项目文件能力");
    expect(html).not.toContain("上传文件/ZIP");
    expect(html).not.toContain("刷新");
  });

  it("maps every management enum without losing the EXPIRING_SOON suffix", () => {
    const html = renderToStaticMarkup(<SessionRail codexes={[
      { codexId: "managed", status: "CODEX_STATUS_IDLE", managementState: "MANAGEMENT_STATE_MANAGED", managedUntilUnixMs: String(Date.now() + 60_000) },
      { codexId: "expiring", status: "CODEX_STATUS_IDLE", managementState: "MANAGEMENT_STATE_EXPIRING_SOON", managedUntilUnixMs: String(Date.now() + 60_000) },
      { codexId: "unmanaged", status: "CODEX_STATUS_IDLE", managementState: "MANAGEMENT_STATE_UNMANAGED" },
    ]} selectedId="expiring" onSelect={() => {}} onArchive={() => {}} onForget={() => {}} />);
    expect(html).toContain("已唤醒");
    expect(html).toContain("即将休眠");
    expect(html).toContain("休眠");
    expect(html).toContain("到期 ");
    expect(html).not.toContain("session-lifecycle-actions");
  });

  it("shows an unmanaged idle Codex as sleeping exactly once", () => {
    const html = renderToStaticMarkup(<SessionRail codexes={[{ codexId: "sleep", title: "测试会话", status: "CODEX_STATUS_IDLE", managementState: "MANAGEMENT_STATE_UNMANAGED" }]} onSelect={() => {}} />);
    expect(html.match(/休眠/g)).toHaveLength(1);
    expect(html).not.toContain("待命");
  });

  it("closes a session menu only for outside pointers and runs inside actions", () => {
    const inside = {}; const menu = { contains: (target) => target === inside };
    expect(isOutsideSessionMenu(menu, inside)).toBe(false);
    expect(isOutsideSessionMenu(menu, {})).toBe(true);
    const close = vi.fn(); const action = vi.fn(); const codex = { codexId: "c" };
    runSessionMenuAction(close, action, codex);
    expect(close).toHaveBeenCalledOnce();
    expect(action).toHaveBeenCalledWith(codex);
  });

  it("keeps a lifecycle failure beside the Codex that initiated it", () => {
    const html = renderToStaticMarkup(<SessionRail codexes={[
      { codexId: "selected", title: "当前", status: "CODEX_STATUS_IDLE", managementState: "MANAGEMENT_STATE_MANAGED" },
      { codexId: "failed", title: "失败会话", status: "CODEX_STATUS_IDLE", managementState: "MANAGEMENT_STATE_MANAGED" },
    ]} selectedId="selected" onSelect={() => {}} onArchive={() => {}} errorId="failed" errorAction="archive" error="Host busy" />);
    const failedEntry = html.slice(html.indexOf("失败会话"));
    expect(failedEntry).toContain("休眠失败：Host busy");
  });

  it("keeps refresh failures separate from a successful stop-management action", () => {
    const html = renderToStaticMarkup(<SessionRail codexes={[]} refreshError="网络中断" />);
    expect(html).toContain("会话列表刷新失败：网络中断");
    expect(html).not.toContain("休眠失败");
  });

  it("renders history, turn, and item completeness plus an unloaded-page notice", () => {
    const html = renderToStaticMarkup(<Timeline history={{
      historyComplete: false,
      page: { nextPageToken: "older" },
      completeness: { incomplete: true, reason: "history import bounded" },
      turns: [{
        turnId: "t", status: "TURN_STATUS_COMPLETED",
        completeness: { truncated: true, reason: "turn clipped" },
        items: [{ itemId: "i", agentMessage: { text: "partial answer" }, completeness: { incomplete: true, reason: "item partial" } }],
      }],
    }} />);
    expect(html).toContain("历史记录不完整");
    expect(html).toContain("还有更早的历史记录尚未加载");
    expect(html).toContain("history import bounded");
    expect(html).toContain("turn clipped");
    expect(html).toContain("item partial");
  });

  it("shows interrupt submission and error states", () => {
    const html = renderToStaticMarkup(<Timeline activeTurn={{ turnId: "t", status: "TURN_STATUS_RUNNING", items: [] }} onStop={() => {}} stopBusy stopError="Host unavailable" />);
    expect(html).toContain("停止中");
    expect(html).toContain("停止失败：Host unavailable");
    expect(html).toContain("disabled");
  });

  it("awaits request actions and exposes failures to the card", async () => {
    const states = [];
    const errors = [];
    const action = vi.fn(async () => { throw new Error("approval conflict"); });
    await expect(performRequestAction(action, (value) => states.push(value), (value) => errors.push(value))).resolves.toBe(false);
    expect(states).toEqual([true, false]);
    expect(errors).toEqual(["", "approval conflict"]);
    expect(action).toHaveBeenCalledOnce();
  });
});
