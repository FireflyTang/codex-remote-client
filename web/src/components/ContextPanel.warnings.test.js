import { describe, expect, it, vi } from "vitest";
import {
  canOpenWorkspaceText,
  canSaveWorkspaceText,
  isRoutineUnmappedAppServerWarning,
  visibleWarnings,
  resolveRequestedWorkspaceFile,
  workspaceEntryForPath,
  workspaceSupported,
} from "./ContextPanel.jsx";

const warning = (message, code = "WARNING_CODE_UNSPECIFIED") => ({ code, message });
const unmapped = (method, payload) =>
  `unmapped app-server event ${method}: ${typeof payload === "string" ? payload : JSON.stringify(payload)}`;

describe("ContextPanel warning noise filtering", () => {
  it("gates workspace UI and text mutations from explicit Host metadata", () => {
    expect(workspaceSupported(undefined)).toBe(false);
    expect(workspaceSupported({ maxInlineUploadBytes: "1" })).toBe(true);
    expect(canOpenWorkspaceText({ textViewable: false })).toBe(false);
    expect(canOpenWorkspaceText({ textViewable: true })).toBe(true);
    expect(canSaveWorkspaceText({ textEditable: true }, { mutationStatus: "WORKSPACE_MUTATION_STATUS_ALLOWED" })).toBe(true);
    expect(canSaveWorkspaceText({ textEditable: false }, { mutationStatus: "WORKSPACE_MUTATION_STATUS_ALLOWED" })).toBe(false);
    expect(canSaveWorkspaceText({ textEditable: true }, { mutationStatus: "WORKSPACE_MUTATION_STATUS_BUSY" })).toBe(false);
    const workspace = { directoriesByPath: { "": { entries: [{ relativePath: "src/app.js", revision: "r1" }] } } };
    expect(workspaceEntryForPath(workspace, "src/app.js")?.revision).toBe("r1");
  });

  it("reads an uncached nested workspace link directly without listing its parent", async () => {
    const controller = { readWorkspaceTextFile: vi.fn(async (codexId, relativePath) => ({ entry: { relativePath, textViewable: true } })) };
    await expect(resolveRequestedWorkspaceFile(controller, "c", { directoriesByPath: {} }, "nested/deep/note.txt")).resolves.toMatchObject({ loaded: true, entry: { relativePath: "nested/deep/note.txt" } });
    expect(controller.readWorkspaceTextFile).toHaveBeenCalledWith("c", "nested/deep/note.txt");
  });

  it("recognizes formal and known lease warnings without changing other formal warnings", () => {
    const fakeLeaseWarning = warning("Management lease expires soon", "WARNING_CODE_MANAGEMENT_EXPIRING_SOON");
    const fieldLeaseWarning = warning("Codex management lease is expiring soon", "WARNING_CODE_UNSPECIFIED");
    expect(visibleWarnings([fakeLeaseWarning, fieldLeaseWarning], { managementState: "MANAGEMENT_STATE_UNMANAGED" })).toEqual([]);
    const visible = visibleWarnings([fakeLeaseWarning, fieldLeaseWarning, warning("runtime remains visible", "WARNING_CODE_RUNTIME_RESTARTED")], { managementState: "MANAGEMENT_STATE_EXPIRING_SOON" });
    expect(visible.map((item) => item.message)).toEqual(["管理租约即将到期，Codex 将进入休眠", "管理租约即将到期，Codex 将进入休眠", "runtime remains visible"]);
    expect(visible.map((item) => item.message).join(" ")).not.toContain("Management lease expires soon");
    expect(visible.map((item) => item.message).join(" ")).not.toContain("Codex management lease is expiring soon");
  });

  it("hides token-usage statistics regardless of payload shape", () => {
    const actual = unmapped("thread/tokenUsage/updated", {
      threadId: "thread-1",
      turnId: "turn-1",
      tokenUsage: {
        total: { totalTokens: 21504, inputTokens: 21296, outputTokens: 208 },
        last: { totalTokens: 21504, inputTokens: 21296, outputTokens: 208 },
        modelContextWindow: 258400,
      },
    });
    expect(isRoutineUnmappedAppServerWarning(actual)).toBe(true);
    expect(isRoutineUnmappedAppServerWarning(unmapped("thread/tokenUsage/updated", "not-json"))).toBe(true);
  });

  it("hides only a parseable running hook start", () => {
    const actual = unmapped("hook/started", {
      threadId: "thread-1",
      turnId: "turn-1",
      run: {
        id: "pre-tool-use:0:/home/me/.codex/hooks.json:exec-1",
        eventName: "preToolUse",
        handlerType: "command",
        executionMode: "sync",
        scope: "turn",
        sourcePath: "/home/me/.codex/hooks.json",
        source: "user",
        displayOrder: 0,
        status: "running",
        statusMessage: null,
        startedAt: 1787555287,
        completedAt: null,
        durationMs: null,
        entries: [],
      },
    });
    expect(isRoutineUnmappedAppServerWarning(actual)).toBe(true);
    expect(isRoutineUnmappedAppServerWarning(unmapped("hook/started", "{bad json"))).toBe(false);
    expect(isRoutineUnmappedAppServerWarning(unmapped("hook/started", { run: { status: "failed" } }))).toBe(false);
    expect(isRoutineUnmappedAppServerWarning(unmapped("hook/started", { run: { status: "completed" } }))).toBe(false);
  });

  it("hides a successful hook completion but preserves failures", () => {
    const completed = {
      threadId: "thread-1",
      turnId: "turn-1",
      run: {
        id: "session-start:1:/home/me/.codex/hooks.json",
        eventName: "sessionStart",
        handlerType: "command",
        executionMode: "sync",
        scope: "thread",
        sourcePath: "/home/me/.codex/hooks.json",
        source: "user",
        displayOrder: 1,
        status: "completed",
        statusMessage: "Loaded local context",
        startedAt: 1787555281,
        completedAt: 1787555281,
        durationMs: 62,
        entries: [{ kind: "context", text: "injected context" }],
      },
    };
    expect(isRoutineUnmappedAppServerWarning(unmapped("hook/completed", completed))).toBe(true);
    expect(isRoutineUnmappedAppServerWarning(unmapped("hook/completed", "not-json"))).toBe(false);
    expect(isRoutineUnmappedAppServerWarning(unmapped("hook/completed", { run: { status: "failed" } }))).toBe(false);
    expect(isRoutineUnmappedAppServerWarning(unmapped("hook/completed", { run: { status: "completed", error: "command failed" } }))).toBe(false);
    expect(isRoutineUnmappedAppServerWarning(unmapped("hook/completed", { run: { status: "completed", failureReason: "exit 1" } }))).toBe(false);
  });

  it("retains formal warnings, malformed hooks, failures, and unknown events", () => {
    const routineHook = unmapped("hook/completed", { run: { status: "completed" } });
    const formalCodes = [
      "WARNING_CODE_LIVE_SESSION_CONCURRENCY_RISK",
      "WARNING_CODE_HISTORY_IMPORT_INCOMPLETE",
      "WARNING_CODE_AUDIT_DEGRADED",
      "WARNING_CODE_RUNTIME_RESTARTED",
    ];
    const warnings = [
      ...formalCodes.map((code) => warning(routineHook, code)),
      warning(unmapped("hook/completed", "{bad json")),
      warning(unmapped("hook/completed", { run: { status: "completed", error: "boom" } })),
      warning(unmapped("item/custom/updated", { itemId: "custom-1" })),
    ];
    expect(visibleWarnings(warnings)).toHaveLength(7);
  });

  it("preserves startup/goal filtering and visible-warning deduplication", () => {
    const visible = warning(unmapped("item/custom/updated", { itemId: "custom-1" }));
    expect(visibleWarnings([
      warning(unmapped("mcpServer/startupStatus/updated", { status: "ready" })),
      warning(unmapped("thread/goal/cleared", { threadId: "thread-1" })),
      visible,
      { ...visible },
    ])).toEqual([{ key: JSON.stringify([visible.code, visible.message]), message: visible.message }]);
  });
});
