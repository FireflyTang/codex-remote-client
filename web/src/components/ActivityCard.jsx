import React, { useState } from "react";
import {
  Brain, CaretDown, CaretRight, CheckCircle, Circle, Clock, DotsThree,
  Files, ListChecks, SpinnerGap, Stop, TerminalWindow, WarningCircle, Wrench, XCircle,
} from "@phosphor-icons/react";
import ReactMarkdown from "react-markdown";
import remarkGfm from "remark-gfm";
import { CompletenessNotice } from "./ContextPanel.jsx";

export const enumTail = (value) => String(value || "").toLowerCase().split("_").at(-1);
const field = (value, camel, snake) => value?.[camel] ?? value?.[snake];
const itemId = (item, index = 0) => item?.itemId || item?.item_id || `item-${index}`;

export function MarkdownContent({ children, className = "", onWorkspaceLink, classifyLink }) {
  const Link = ({ href = "", children: linkChildren }) => {
    const kind = classifyLink?.(href) || "external";
    const intercept = kind === "workspace" || kind === "outside";
    return <a href={href} target={kind === "external" ? "_blank" : undefined} rel={kind === "external" ? "noopener noreferrer" : undefined} onClick={(event) => { if (intercept) { event.preventDefault(); onWorkspaceLink?.(href); } }}>{linkChildren}</a>;
  };
  return <div className={`prose markdown-content ${className}`.trim()}><ReactMarkdown remarkPlugins={[remarkGfm]} components={{ a: Link }}>{String(children || "")}</ReactMarkdown></div>;
}

export function activityKind(item) {
  if (item?.reasoningSummary || item?.reasoning_summary) return "reasoning";
  if (item?.plan) return "plan";
  if (item?.command) return "command";
  if (item?.tool) return "tool";
  if (item?.fileChange || item?.file_change) return "files";
  return "unknown";
}

function commandSucceeded(item) {
  if (activityKind(item) !== "command" || enumTail(item.status) !== "completed") return false;
  const value = item.command;
  const hasExitCode = Boolean(field(value, "hasExitCode", "has_exit_code"));
  return !hasExitCode || Number(field(value, "exitCode", "exit_code") || 0) === 0;
}

export function isFoldableSuccess(item) {
  return activityKind(item) === "tool"
    ? enumTail(item.status) === "completed"
    : commandSucceeded(item);
}

export function buildActivityRows(items, expanded = new Set()) {
  const rows = [];
  for (let index = 0; index < items.length;) {
    if (!isFoldableSuccess(items[index])) {
      rows.push({ kind: "item", item: items[index], key: itemId(items[index], index) });
      index += 1;
      continue;
    }
    let end = index + 1;
    while (end < items.length && isFoldableSuccess(items[end])) end += 1;
    const segment = items.slice(index, end);
    if (segment.length < 3) {
      segment.forEach((item, offset) => rows.push({ kind: "item", item, key: itemId(item, index + offset) }));
      index = end;
      continue;
    }
    const key = `${itemId(segment[0], index)}:${itemId(segment.at(-1), end - 1)}:${index}`;
    const hidden = segment.length - 2;
    if (expanded.has(key)) {
      segment.forEach((item, offset) => rows.push({ kind: "item", item, key: itemId(item, index + offset) }));
      rows.push({ kind: "fold", key, hidden, expanded: true });
    } else {
      rows.push({ kind: "item", item: segment[0], key: itemId(segment[0], index) });
      rows.push({ kind: "fold", key, hidden, expanded: false });
      rows.push({ kind: "item", item: segment.at(-1), key: itemId(segment.at(-1), end - 1) });
    }
    index = end;
  }
  return rows;
}

function Disclosure({ title, meta = "", icon: Icon, openByDefault = false, children, tone = "" }) {
  const [open, setOpen] = useState(openByDefault);
  return <section className={`activity-row activity-disclosure ${tone}`.trim()}>
    <button type="button" className="activity-row-button" aria-expanded={open} aria-label={`${open ? "收起" : "展开"} ${title}`} onClick={() => setOpen((value) => !value)}>
      <span className="activity-node">{Icon && <Icon size={16} weight="bold" />}</span>
      <strong>{title}</strong>{meta && <span className="activity-meta">{meta}</span>}
      {open ? <CaretDown size={15} /> : <CaretRight size={15} />}
    </button>
    {open && <div className="activity-detail">{children}</div>}
  </section>;
}

function statusLabel(status) {
  const value = enumTail(status);
  if (value === "completed") return "完成";
  if (value === "failed") return "失败";
  if (value === "cancelled") return "取消";
  if (value === "running") return "运行中";
  return "等待";
}

function ReasoningActivity({ value }) {
  return <section className="activity-row narration-activity" aria-label="分析摘要">
    <span className="activity-node"><Brain size={17} weight="duotone" /></span>
    <div><strong>分析摘要</strong><MarkdownContent className="narration-copy">{value?.text}</MarkdownContent></div>
  </section>;
}

function StepIcon({ status }) {
  const value = enumTail(status);
  if (value === "completed") return <CheckCircle size={16} weight="fill" />;
  if (value === "running" || value === "in_progress") return <SpinnerGap size={16} className="activity-spin" />;
  if (value === "failed") return <XCircle size={16} weight="fill" />;
  return <Circle size={16} />;
}

function PlanActivity({ value }) {
  return <section className="activity-row plan-activity" aria-label="计划">
    <span className="activity-node"><ListChecks size={17} weight="duotone" /></span>
    <div className="plan-activity-copy"><strong>计划</strong><ol>{(value?.steps || []).map((step, index) => <li key={`${step.text}-${index}`} data-status={enumTail(step.status)}><StepIcon status={step.status} /><span>{step.text}</span></li>)}</ol></div>
  </section>;
}

function CommandActivity({ item }) {
  const value = item.command || {};
  const argv = value.argv || [];
  const title = argv.length ? argv.join(" ") : "命令执行";
  const status = enumTail(item.status);
  const hasExitCode = Boolean(field(value, "hasExitCode", "has_exit_code"));
  const exitCode = Number(field(value, "exitCode", "exit_code") || 0);
  const failed = status === "failed" || (hasExitCode && exitCode !== 0);
  const open = status === "running" || failed;
  const meta = hasExitCode ? `退出码 ${exitCode}` : statusLabel(item.status);
  return <Disclosure title={title} meta={meta} icon={failed ? WarningCircle : TerminalWindow} openByDefault={open} tone={failed ? "activity-failed" : "command-activity"}>
    {value.cwd && <div className="activity-muted">目录：{value.cwd}</div>}
    <pre>{value.output || "暂无输出"}</pre>
  </Disclosure>;
}

function ToolActivity({ item }) {
  const value = item.tool || {};
  const title = field(value, "toolName", "tool_name") || "工具调用";
  const status = enumTail(item.status);
  const failed = status === "failed";
  return <Disclosure title={title} meta={statusLabel(item.status)} icon={failed ? WarningCircle : Wrench} openByDefault={status === "running" || failed} tone={failed ? "activity-failed" : "tool-activity"}>
    {value.summary && <p>{value.summary}</p>}
    {field(value, "resultSummary", "result_summary") && <pre>{field(value, "resultSummary", "result_summary")}</pre>}
  </Disclosure>;
}

function FileChangeActivity({ item }) {
  const value = item.fileChange || item.file_change || {};
  const changes = value.changes || [];
  const diff = field(value, "unifiedDiff", "unified_diff") || "";
  return <section className="activity-row file-activity" aria-label="文件修改">
    <div className="file-activity-title"><span className="activity-node"><Files size={17} weight="duotone" /></span><strong>文件修改</strong><span className="activity-meta">{changes.length} 个文件</span></div>
    <ul>{changes.map((change, index) => <li key={`${change.path || change.newPath || change.new_path}-${index}`}>{change.path || change.newPath || change.new_path}</li>)}</ul>
    {diff && <Disclosure title="文件差异" icon={Files} tone="diff-disclosure"><pre className="diff">{diff}</pre></Disclosure>}
  </section>;
}

function UnknownActivity({ item }) {
  return <Disclosure title="未识别的活动" meta={statusLabel(item.status)} icon={DotsThree} openByDefault={enumTail(item.status) !== "completed"}><pre>{JSON.stringify(item, null, 2)}</pre></Disclosure>;
}

export function ActivityItem({ item }) {
  const kind = activityKind(item);
  let content;
  if (kind === "reasoning") content = <ReasoningActivity value={item.reasoningSummary || item.reasoning_summary} />;
  else if (kind === "plan") content = <PlanActivity value={item.plan} />;
  else if (kind === "command") content = <CommandActivity item={item} />;
  else if (kind === "tool") content = <ToolActivity item={item} />;
  else if (kind === "files") content = <FileChangeActivity item={item} />;
  else content = <UnknownActivity item={item} />;
  return <div className="activity-item">{content}<CompletenessNotice completeness={item?.completeness} compact /></div>;
}

function turnPresentation(turn) {
  const status = enumTail(turn?.status);
  if (status === "running") return { label: "Codex 正在工作", icon: SpinnerGap, tone: "running" };
  if (status === "completed") return { label: "任务完成", icon: CheckCircle, tone: "completed" };
  if (status === "failed") return { label: "任务失败", icon: XCircle, tone: "failed" };
  if (status === "interrupted") return { label: "已停止", icon: Stop, tone: "interrupted" };
  return { label: "执行过程", icon: Clock, tone: "unknown" };
}

function elapsed(turn) {
  const started = Number(field(turn, "startedAtUnixMs", "started_at_unix_ms") || 0);
  const ended = Number(field(turn, "completedAtUnixMs", "completed_at_unix_ms") || (enumTail(turn?.status) === "running" ? Date.now() : started));
  const seconds = Math.max(0, Math.floor((ended - started) / 1000));
  return `${String(Math.floor(seconds / 60)).padStart(2, "0")}:${String(seconds % 60).padStart(2, "0")}`;
}

export default function ActivityCard({ turn, items, onStop, stopBusy = false, stopError = "" }) {
  const [expanded, setExpanded] = useState(() => new Set());
  const presentation = turnPresentation(turn);
  const HeaderIcon = presentation.icon;
  const running = presentation.tone === "running";
  const rows = buildActivityRows(items || [], expanded);
  const toggleFold = (key) => setExpanded((current) => {
    const next = new Set(current);
    if (next.has(key)) next.delete(key); else next.add(key);
    return next;
  });
  return <section className={`activity-card process-card activity-${presentation.tone}`} aria-label="执行过程">
    <header className="activity-card-header">
      <HeaderIcon size={17} weight={presentation.tone === "completed" ? "fill" : "bold"} className={running ? "activity-spin" : ""} />
      <strong>{presentation.label}</strong><span>{elapsed(turn)}</span>
      {running && onStop && <button className="activity-stop" type="button" aria-label="停止当前任务" disabled={stopBusy} onClick={onStop}><Stop size={14} weight="fill" />{stopBusy ? "停止中…" : "停止"}</button>}
    </header>
    {stopError && <div className="inline-error" role="alert">停止失败：{stopError}</div>}
    {rows.length > 0 && <div className="activity-rows">{rows.map((row) => row.kind === "item"
      ? <ActivityItem item={row.item} key={row.key} />
      : <button type="button" className="activity-fold" aria-expanded={row.expanded} key={`fold-${row.key}`} onClick={() => toggleFold(row.key)}>{row.expanded ? <CaretDown size={15} /> : <CaretRight size={15} />}<span>{row.expanded ? `收起 ${row.hidden} 个步骤` : `已折叠 ${row.hidden} 个步骤`}</span></button>)}</div>}
  </section>;
}
