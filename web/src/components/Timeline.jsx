import React, { useState } from "react";
import { CompletenessNotice } from "./ContextPanel.jsx";

const enumTail = (value) => String(value || "").toLowerCase().split("_").at(-1);
const field = (item, camel, snake) => item?.[camel] ?? item?.[snake];

function MarkdownLike({ children }) {
  const text = String(children || "");
  return <div className="prose">{text.split("\n").map((line, index) => <React.Fragment key={index}>{line || " "}{index < text.split("\n").length - 1 && <br />}</React.Fragment>)}</div>;
}

function Collapsible({ title, meta, children, openByDefault = false, tone = "" }) {
  const [open, setOpen] = useState(openByDefault);
  return (
    <section className={`item-card ${tone}`}>
      <button className="item-card-head" type="button" aria-expanded={open} onClick={() => setOpen((value) => !value)}>
        <span className="disclosure">{open ? "⌄" : "›"}</span><strong>{title}</strong>{meta && <span>{meta}</span>}
      </button>
      {open && <div className="item-card-body">{children}</div>}
    </section>
  );
}

function UserMessage({ value }) {
  const parts = value?.input || [];
  const text = parts.map((part) => field(part, "text", "text")?.text ?? part?.text?.text ?? "").filter(Boolean).join("\n");
  return <article className="message user-message"><div className="message-role">你</div><MarkdownLike>{text}</MarkdownLike></article>;
}

function Plan({ value }) {
  return <section className="plan-card"><div className="item-label">计划</div><ol>{(value?.steps || []).map((step, index) => {
    const status = enumTail(step.status);
    return <li key={`${step.text}-${index}`} data-status={status}><span className="step-dot">{status === "completed" ? "✓" : status === "in_progress" || status === "running" ? "●" : "○"}</span><span>{step.text}</span></li>;
  })}</ol></section>;
}

function Command({ value, status }) {
  const argv = value?.argv || [];
  const done = Boolean(value?.hasExitCode ?? value?.has_exit_code);
  return <Collapsible title={argv.length ? argv.join(" ") : "命令执行"} meta={done ? `退出码 ${value?.exitCode ?? value?.exit_code ?? 0}` : enumTail(status) === "running" ? "运行中" : ""} openByDefault={enumTail(status) === "running"} tone="command-card">
    {value?.cwd && <div className="muted">目录：{value.cwd}</div>}
    <pre>{value?.output || "（暂无输出）"}</pre>
  </Collapsible>;
}

function Tool({ value, status }) {
  return <Collapsible title={value?.toolName || value?.tool_name || "工具调用"} meta={enumTail(status)}>
    {value?.summary && <p>{value.summary}</p>}
    {(value?.resultSummary || value?.result_summary) && <pre>{value.resultSummary || value.result_summary}</pre>}
  </Collapsible>;
}

function FileChange({ value }) {
  const changes = value?.changes || [];
  return <Collapsible title={`文件修改 · ${changes.length}`} openByDefault tone="file-card">
    <ul className="change-list">{changes.map((change, index) => <li key={`${change.path}-${index}`}><span className={`change-kind ${enumTail(change.kind)}`}>{enumTail(change.kind).slice(0, 1).toUpperCase() || "M"}</span>{change.path || change.newPath || change.new_path}</li>)}</ul>
    {(value?.unifiedDiff || value?.unified_diff) && <pre className="diff">{value.unifiedDiff || value.unified_diff}</pre>}
  </Collapsible>;
}

export function ItemView({ item }) {
  const content = item?.userMessage || item?.user_message ? ["user", item.userMessage || item.user_message]
    : item?.agentMessage || item?.agent_message ? ["agent", item.agentMessage || item.agent_message]
      : item?.reasoningSummary || item?.reasoning_summary ? ["reasoning", item.reasoningSummary || item.reasoning_summary]
        : item?.plan ? ["plan", item.plan]
          : item?.command ? ["command", item.command]
            : item?.tool ? ["tool", item.tool]
              : item?.fileChange || item?.file_change ? ["files", item.fileChange || item.file_change] : ["unknown", null];
  let view;
  switch (content[0]) {
    case "user": view = <UserMessage value={content[1]} />; break;
    case "agent": view = <article className="message agent-message"><div className="message-role">Codex</div><MarkdownLike>{content[1]?.text}</MarkdownLike></article>; break;
    case "reasoning": view = <Collapsible title="分析摘要"><MarkdownLike>{content[1]?.text}</MarkdownLike></Collapsible>; break;
    case "plan": view = <Plan value={content[1]} />; break;
    case "command": view = <Command value={content[1]} status={item.status} />; break;
    case "tool": view = <Tool value={content[1]} status={item.status} />; break;
    case "files": view = <FileChange value={content[1]} />; break;
    default: view = <Collapsible title="未识别的活动"><pre>{JSON.stringify(item, null, 2)}</pre></Collapsible>;
  }
  return <div className="item-with-completeness">{view}<CompletenessNotice completeness={item?.completeness} compact /></div>;
}

export function TurnView({ turn, active = false, onStop, stopBusy = false, stopError = "" }) {
  const status = enumTail(turn?.status);
  const running = status === "running" || active;
  return <section className={`turn-card turn-${status || "unknown"}`}>
    <header className="turn-head"><span className={`status-dot ${running ? "pulse" : ""}`} /><strong>{running ? "Codex 正在工作" : status === "completed" ? "任务完成" : status === "failed" ? "任务失败" : status === "interrupted" ? "已停止" : "任务记录"}</strong>{running && onStop && <button className="danger-ghost" type="button" disabled={stopBusy} onClick={onStop}>{stopBusy ? "停止中…" : "■ 停止"}</button>}</header>
    {stopError && <div className="inline-error" role="alert">停止失败：{stopError}</div>}
    {turn?.failure && <div className="inline-error">{turn.failure.message || "任务失败"}</div>}
    <CompletenessNotice completeness={turn?.completeness} compact />
    <div className="turn-items">{(turn?.items || []).map((item, index) => <ItemView item={item} key={item.itemId || item.item_id || index} />)}</div>
  </section>;
}

export function Timeline({ history, activeTurn, onStop, stopBusy = false, stopError = "" }) {
  const turns = history?.turns || [];
  const activeId = activeTurn?.turnId || activeTurn?.turn_id;
  const visible = activeId ? turns.filter((turn) => (turn.turnId || turn.turn_id) !== activeId) : turns;
  const incomplete = history?.historyComplete === false || history?.history_complete === false;
  const nextPageToken = history?.nextPageToken || history?.next_page_token || history?.page?.nextPageToken || history?.page?.next_page_token;
  const notices = <>{history?.error && <div className="inline-error" role="alert">历史记录加载失败：{history.error}</div>}<CompletenessNotice completeness={history?.completeness} />{incomplete && <div className="timeline-notice">历史记录不完整，部分较早内容可能未导入。</div>}{nextPageToken && <div className="timeline-notice">还有更早的历史记录尚未加载。</div>}</>;
  if (!visible.length && !activeTurn) return <div className="timeline">{notices}<div className="timeline-empty"><div className="empty-orb">✦</div><h2>从一个任务开始</h2><p>描述你希望 Codex 在项目中完成的工作。</p></div></div>;
  return <div className="timeline">{notices}{visible.map((turn, index) => <TurnView turn={turn} key={turn.turnId || turn.turn_id || index} />)}{activeTurn && <TurnView turn={activeTurn} active onStop={onStop} stopBusy={stopBusy} stopError={stopError} />}</div>;
}
