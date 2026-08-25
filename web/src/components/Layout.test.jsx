import React from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { afterEach, describe, expect, it, vi } from "vitest";
import App, { Composer, projectDialogReturnTarget, readLayoutPreference, renewForegroundLease, toggleMobilePanel } from "../App.jsx";
import { OpenProjectDialog } from "./Dialogs.jsx";

function controllerFor(state) {
  return new Proxy({ subscribe: () => () => {}, getState: () => state }, { get(target, key) { return target[key] || (() => Promise.resolve()); } });
}

const connectedState = {
  connection: { status: "connected", hostInfo: { name: "devbox" } },
  codexes: [{ codexId: "codex-1", title: "Project A", cwd: "/src/project-a", status: "CODEX_STATUS_IDLE" }],
  selectedCodexId: "codex-1",
  viewsByCodex: { "codex-1": { codex: { codexId: "codex-1", title: "Project A", cwd: "/src/project-a", status: "CODEX_STATUS_IDLE" }, pendingRequests: [] } },
  historyByCodex: { "codex-1": { turns: [] } }, draftsByCodex: {},
};

describe("responsive workspace layout", () => {
  afterEach(() => vi.unstubAllGlobals());

  it("keeps desktop edge controls and mobile drawer controls available", () => {
    const html = renderToStaticMarkup(<App controller={controllerFor(connectedState)} />);
    expect(html).toContain('aria-label="收起会话栏"');
    expect(html).toContain('aria-label="收起项目面板"');
    expect(html).toContain('aria-label="打开会话栏"');
    expect(html).toContain('aria-label="打开项目面板"');
    expect(html).toContain('aria-label="关闭会话栏"');
    expect(html).toContain('aria-label="关闭项目面板"');
    expect(html).toContain("mobile-toolrail");
    expect(html).toContain('aria-controls="session-panel"');
    expect(html).toContain('aria-controls="context-panel"');
    expect(html).toContain('aria-expanded="true"');
  });

  it("reads persisted collapsed state without making storage mandatory", () => {
    vi.stubGlobal("localStorage", { getItem: (key) => key.endsWith("leftCollapsed") ? "true" : null });
    expect(readLayoutPreference("codexRemote.layout.leftCollapsed")).toBe(true);
    expect(readLayoutPreference("codexRemote.layout.rightCollapsed", false)).toBe(false);
    const persisted = renderToStaticMarkup(<App controller={controllerFor(connectedState)} />);
    expect(persisted).toContain('aria-label="展开会话栏"');
    expect(persisted).toMatch(/id="session-panel"[^>]*aria-hidden="true"[^>]*inert=""/);
    vi.stubGlobal("localStorage", { getItem: () => { throw new Error("blocked"); } });
    expect(readLayoutPreference("x", true)).toBe(true);
  });

  it("keeps mobile drawers mutually exclusive and closes the selected drawer on repeat", () => {
    expect(toggleMobilePanel("", "sessions")).toBe("sessions");
    expect(toggleMobilePanel("sessions", "context")).toBe("context");
    expect(toggleMobilePanel("context", "context")).toBe("");
  });

  it("renews foreground leases without assuming a controller promise", async () => {
    const sync = { setForegroundCodexIds: vi.fn() };
    await expect(renewForegroundLease(sync, ["codex-1"])).resolves.toBeUndefined();
    expect(sync.setForegroundCodexIds).toHaveBeenCalledWith(["codex-1"]);
    await expect(renewForegroundLease({ setForegroundCodexIds: () => Promise.reject(new Error("offline")) }, [])).resolves.toBeUndefined();
    await expect(renewForegroundLease({ setForegroundCodexIds: () => { throw new Error("offline"); } }, [])).resolves.toBeUndefined();
  });

  it("removes closed mobile drawers from the accessibility tree", () => {
    vi.stubGlobal("matchMedia", () => ({ matches: true, addEventListener: vi.fn(), removeEventListener: vi.fn() }));
    const html = renderToStaticMarkup(<App controller={controllerFor(connectedState)} />);
    expect(html).toMatch(/id="session-panel"[^>]*aria-hidden="true"[^>]*inert=""/);
    expect(html).toMatch(/id="context-panel"[^>]*aria-hidden="true"[^>]*inert=""/);
    expect(html.match(/aria-expanded="false"/g)?.length).toBeGreaterThanOrEqual(2);
  });

  it("hands drawer focus to the project dialog and restores to a visible trigger", () => {
    const hiddenDrawerTrigger = { focus: vi.fn() };
    const visibleMobileTrigger = { focus: vi.fn() };
    expect(projectDialogReturnTarget({ isMobile: true, mobilePanel: "sessions", source: hiddenDrawerTrigger, mobileTrigger: visibleMobileTrigger })).toBe(visibleMobileTrigger);
    expect(projectDialogReturnTarget({ isMobile: false, mobilePanel: "", source: hiddenDrawerTrigger, mobileTrigger: visibleMobileTrigger })).toBe(hiddenDrawerTrigger);
    expect(hiddenDrawerTrigger.focus).not.toHaveBeenCalled();
    const dialog = renderToStaticMarkup(<OpenProjectDialog controller={{}} onClose={() => {}} />);
    expect(dialog).toContain("autofocus");
    expect(dialog).toContain('placeholder="/home/me/sources/project"');
  });

  it("shows Send for idle Codex and a prominent Stop action while running", () => {
    const controller = { setDraft: vi.fn(), startTurn: vi.fn() };
    const idle = renderToStaticMarkup(<Composer controller={controller} codex={{ codexId: "c", status: "CODEX_STATUS_IDLE" }} draft="do it" connected />);
    expect(idle).toContain("send-button");
    expect(idle).toContain("发送");
    expect(idle).not.toContain("stop-button");

    const running = renderToStaticMarkup(<Composer controller={controller} codex={{ codexId: "c", status: "CODEX_STATUS_RUNNING" }} draft="" connected activeTurn={{ turnId: "t", status: "TURN_STATUS_RUNNING" }} onStop={() => {}} />);
    expect(running).toContain("stop-button");
    expect(running).toContain("停止任务");
    expect(running).not.toContain("send-button");
    expect(running).toContain("任务执行中，可随时停止");
  });
});
