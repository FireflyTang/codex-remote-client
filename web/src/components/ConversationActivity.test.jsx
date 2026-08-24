import React from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { describe, expect, it } from "vitest";
import ActivityCard, { ActivityItem, buildActivityRows } from "./ActivityCard.jsx";
import { TurnView, groupTurnItems } from "./Timeline.jsx";

const success = (id, kind = "command") => kind === "command"
  ? { itemId: id, status: "ITEM_STATUS_COMPLETED", command: { argv: [id], output: `${id} output`, hasExitCode: true, exitCode: 0 } }
  : { itemId: id, status: "ITEM_STATUS_COMPLETED", tool: { toolName: id, summary: `${id} summary` } };

describe("conversation activity presentation", () => {
  it("keeps successful command/tool details closed by default", () => {
    const html = renderToStaticMarkup(<ActivityCard turn={{ status: "TURN_STATUS_COMPLETED" }} items={[success("go test"), success("read_file", "tool")]} />);
    expect(html).toContain("go test");
    expect(html).toContain("read_file");
    expect(html).not.toContain("go test output");
    expect(html).not.toContain("read_file summary");
    expect(html).toContain('aria-label="展开 go test"');
  });

  it("folds the middle of 3+ successful steps and can expand the complete segment", () => {
    const items = [success("one"), success("two", "tool"), success("three"), success("four", "tool")];
    const folded = buildActivityRows(items);
    expect(folded.map((row) => row.kind === "item" ? row.item.itemId : `fold:${row.hidden}`)).toEqual(["one", "fold:2", "four"]);
    const foldKey = folded.find((row) => row.kind === "fold").key;
    const expanded = buildActivityRows(items, new Set([foldKey]));
    expect(expanded.filter((row) => row.kind === "item").map((row) => row.item.itemId)).toEqual(["one", "two", "three", "four"]);
    expect(expanded.at(-1)).toMatchObject({ kind: "fold", expanded: true, hidden: 2 });
  });

  it("never hides running or failed work and lets critical items break fold segments", () => {
    const running = { itemId: "running", status: "ITEM_STATUS_RUNNING", command: { argv: ["watch"], output: "live output" } };
    const failed = { itemId: "failed", status: "ITEM_STATUS_FAILED", tool: { toolName: "broken", resultSummary: "failure detail" } };
    const items = [success("a"), success("b"), success("c"), running, success("d"), success("e"), success("f"), failed];
    const rows = buildActivityRows(items);
    const visible = rows.filter((row) => row.kind === "item").map((row) => row.item.itemId);
    expect(visible).toContain("running");
    expect(visible).toContain("failed");
    expect(rows.filter((row) => row.kind === "fold")).toHaveLength(2);
    const html = renderToStaticMarkup(<ActivityCard turn={{ status: "TURN_STATUS_RUNNING" }} items={items} onStop={() => {}} />);
    expect(html).toContain("watch");
    expect(html).toContain("broken");
    expect(html).toContain("live output");
    expect(html).toContain("failure detail");
  });

  it("shows changed files first and keeps unified diff behind a second disclosure", () => {
    const html = renderToStaticMarkup(<ActivityItem item={{ itemId: "files", status: "ITEM_STATUS_COMPLETED", fileChange: { changes: [{ path: "main.go" }, { path: "main_test.go" }], unifiedDiff: "+ hidden diff" } }} />);
    expect(html).toContain("文件修改");
    expect(html).toContain("2 个文件");
    expect(html).toContain("main.go");
    expect(html).toContain('aria-label="展开 文件差异"');
    expect(html).not.toContain("+ hidden diff");
  });

  it("preserves message/process interleaving and renders final agent after process", () => {
    const items = [
      { itemId: "user", userMessage: { input: [{ text: { text: "start" } }] } },
      { itemId: "reason", reasoningSummary: { text: "**inspect**" } },
      success("go test"),
      { itemId: "agent", agentMessage: { text: "## Final\nDone" } },
      { itemId: "after", tool: { toolName: "after_final" }, status: "ITEM_STATUS_RUNNING" },
    ];
    expect(groupTurnItems(items).map((group) => group.kind)).toEqual(["message", "process", "message", "process"]);
    const html = renderToStaticMarkup(<TurnView turn={{ status: "TURN_STATUS_RUNNING", items }} />);
    expect(html.indexOf("start")).toBeLessThan(html.indexOf("分析摘要"));
    expect(html.indexOf("go test")).toBeLessThan(html.indexOf("<h2>Final</h2>"));
    expect(html.indexOf("<h2>Final</h2>")).toBeLessThan(html.indexOf("after_final"));
    expect(html).toContain("<strong>inspect</strong>");
  });

  it("renders reasoning and agent text as Markdown while command output stays literal", () => {
    const html = renderToStaticMarkup(<TurnView turn={{ status: "TURN_STATUS_RUNNING", items: [
      { itemId: "reason", reasoningSummary: { text: "**reasoned**" } },
      { itemId: "command", status: "ITEM_STATUS_RUNNING", command: { argv: ["demo"], output: "**not bold**" } },
      { itemId: "agent", agentMessage: { text: "**final bold**" } },
    ] }} />);
    expect(html).toContain("<strong>reasoned</strong>");
    expect(html).toContain("<strong>final bold</strong>");
    expect(html).toContain("<pre>**not bold**</pre>");
    expect(html).not.toContain("<strong>not bold</strong>");
  });
});
