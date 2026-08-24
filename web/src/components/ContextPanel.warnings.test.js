import { describe, expect, it } from "vitest";
import {
  isRoutineUnmappedAppServerWarning,
  visibleWarnings,
} from "./ContextPanel.jsx";

const warning = (message, code = "WARNING_CODE_UNSPECIFIED") => ({ code, message });
const unmapped = (method, payload) =>
  `unmapped app-server event ${method}: ${typeof payload === "string" ? payload : JSON.stringify(payload)}`;

describe("ContextPanel warning noise filtering", () => {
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
