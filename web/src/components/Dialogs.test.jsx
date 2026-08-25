import React from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { describe, expect, it, vi } from "vitest";
import { browseDirectory, directoryNotFound, initialProjectDirectory, LAST_PROJECT_DIRECTORY_KEY, LifecycleDialog, OpenProjectDialog, parentDirectory, performProjectAction, performRememberedProjectAction } from "./Dialogs.jsx";

describe("Open project flow", () => {
  it("makes sleep reversible and limits forgetting to an explicit warning dialog", () => {
    const archived = renderToStaticMarkup(<LifecycleDialog action="archive" codex={{ title: "Demo" }} onClose={() => {}} />);
    expect(archived).toContain("休眠 Codex");
    expect(archived).toContain("发送新任务会自动唤醒");
    const forgotten = renderToStaticMarkup(<LifecycleDialog action="forget" codex={{ title: "Demo" }} onClose={() => {}} />);
    expect(forgotten).toContain("不会删除 native session 或工作目录");
    expect(forgotten).toContain("新的 codex_id");
    expect(forgotten).toContain("忘记记录");
  });
  it("starts with the directory browser and keeps manual input secondary", () => {
    const html = renderToStaticMarkup(<OpenProjectDialog controller={{}} onClose={() => {}} />);
    expect(html).toContain("打开项目");
    expect(html).toContain("项目目录");
    expect(html).toContain('aria-label="目录浏览器"');
    expect(html).toContain("输入路径");
    expect(html).toMatch(/<label hidden="">手工输入项目目录/);
    expect(html).toContain("继续");
    expect(html).not.toContain("目录不存在时自动创建");
  });

  it("prefers the last successful directory, then the selected Codex, then Host default", async () => {
    const remembered = { getItem: vi.fn(() => "/remembered/project") };
    const controller = { getState: () => ({ selectedCodexId: "c", codexes: [{ codexId: "c", cwd: "/selected/project" }] }) };
    expect(initialProjectDirectory(controller, remembered)).toBe("/remembered/project");
    expect(initialProjectDirectory(controller, { getItem: () => "" })).toBe("/selected/project");
    expect(initialProjectDirectory({ getState: () => ({ codexes: [] }) }, { getItem: () => null })).toBe("");

    const listDirectories = vi.fn(async () => ({ parentPath: "/host/default", directories: [] }));
    await expect(browseDirectory({ listDirectories }, "")).resolves.toMatchObject({ path: "/host/default" });
    expect(listDirectories).toHaveBeenCalledWith("");
  });

  it("remembers a directory only after its project action succeeds", async () => {
    const values = new Map();
    const storage = { getItem: (key) => values.get(key) || null, setItem: (key, value) => values.set(key, value) };
    const controller = { createCodex: vi.fn(async () => ({})) };
    await performRememberedProjectAction(controller, "new", { cwd: "/work/success" }, storage);
    expect(values.get(LAST_PROJECT_DIRECTORY_KEY)).toBe("/work/success");
    controller.createCodex.mockRejectedValueOnce(new Error("failed"));
    await expect(performRememberedProjectAction(controller, "new", { cwd: "/work/failed" }, storage)).rejects.toThrow("failed");
    expect(values.get(LAST_PROJECT_DIRECTORY_KEY)).toBe("/work/success");
  });

  it("loads each child path immediately for continuous directory descent", async () => {
    const listDirectories = vi.fn(async (path) => ({ parentPath: path, directories: [{ name: "next", path: `${path}/next` }] }));
    const controller = { listDirectories };
    const first = await browseDirectory(controller, "/home");
    const second = await browseDirectory(controller, first.directories[0].path);
    expect(listDirectories.mock.calls).toEqual([["/home"], ["/home/next"]]);
    expect(second.path).toBe("/home/next");
    expect(parentDirectory("/home/next/")).toBe("/home");
  });

  it("uses the controller-owned selection exactly once for new and imported sessions", async () => {
    const controller = { createCodex: vi.fn(), importSession: vi.fn(), selectCodex: vi.fn() };
    const sessions = [{ sessionId: "history", source: "CODEX" }, { sessionId: "managed", managedCodexId: "codex-7" }];
    await performProjectAction(controller, "new", { cwd: "/src/p", title: "P", sessions });
    await performProjectAction(controller, "history", { cwd: "/src/p", sessions });
    await performProjectAction(controller, "managed", { cwd: "/src/p", sessions });
    expect(controller.createCodex).toHaveBeenCalledOnce();
    expect(controller.createCodex).toHaveBeenCalledWith({ cwd: "/src/p", title: "P", createDirectoryIfMissing: false });
    expect(controller.importSession).toHaveBeenCalledOnce();
    expect(controller.importSession).toHaveBeenCalledWith({ sessionId: "history", source: "CODEX" });
    expect(controller.selectCodex).toHaveBeenCalledOnce();
    expect(controller.selectCodex).toHaveBeenCalledWith("codex-7");
  });

  it("recognizes the formal missing-directory code and creates only after confirmation", async () => {
    expect(directoryNotFound({ detail: { code: "ERROR_CODE_DIRECTORY_NOT_FOUND" }, message: "localized" })).toBe(true);
    expect(directoryNotFound(new Error("ERROR_CODE_DIRECTORY_NOT_FOUND: absent"))).toBe(true);
    expect(directoryNotFound(new Error("directory does not exist: /home/test/123"))).toBe(true);
    expect(directoryNotFound(new Error("Directory Does Not Exist: /tmp/new-project"))).toBe(true);
    expect(directoryNotFound({ detail: { code: "ERROR_CODE_DIRECTORY_NOT_ACCESSIBLE" } })).toBe(false);
    expect(directoryNotFound({ detail: { code: "ERROR_CODE_DIRECTORY_NOT_ACCESSIBLE" }, message: "directory does not exist: /home/test/private" })).toBe(false);
    expect(directoryNotFound({ detail: { code: "ERROR_CODE_DIRECTORY_CREATE_FAILED" }, message: "directory does not exist: /read-only/new" })).toBe(false);
    expect(directoryNotFound({ detail: { code: "ERROR_CODE_INTERNAL_ERROR" }, message: "directory does not exist: /tmp/new" })).toBe(true);
    expect(directoryNotFound(new Error("directory is not accessible: /home/test/private"))).toBe(false);
    expect(directoryNotFound(new Error("Host runtime does not exist"))).toBe(false);
    const createCodex = vi.fn();
    await performProjectAction({ createCodex }, "new", { cwd: "/src/new", createDirectoryIfMissing: true });
    expect(createCodex).toHaveBeenCalledOnce();
    expect(createCodex).toHaveBeenCalledWith({ cwd: "/src/new", title: "", createDirectoryIfMissing: true });
  });
});
