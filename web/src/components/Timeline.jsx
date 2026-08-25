import React from "react";
import { Sparkle } from "@phosphor-icons/react";
import ActivityCard, { ActivityItem, MarkdownContent, enumTail } from "./ActivityCard.jsx";
import { CompletenessNotice } from "./ContextPanel.jsx";
import "../conversation-polish.css";

export { MarkdownContent };

const field = (item, camel, snake) => item?.[camel] ?? item?.[snake];

function messageKind(item) {
  if (item?.userMessage || item?.user_message) return "user";
  if (item?.agentMessage || item?.agent_message) return "agent";
  return "";
}

function UserMessage({ value }) {
  const text = (value?.input || []).map((part) => field(part, "text", "text")?.text ?? "").filter(Boolean).join("\n");
  return <article className="message user-message"><div className="message-role">你</div><div className="prose">{text}</div></article>;
}

export function ItemView({ item, onWorkspaceLink, classifyLink }) {
  const kind = messageKind(item);
  if (!kind) return <ActivityItem item={item} />;
  const value = kind === "user" ? item.userMessage || item.user_message : item.agentMessage || item.agent_message;
  const view = kind === "user"
    ? <UserMessage value={value} />
    : <article className="message agent-message"><div className="message-role">Codex</div><MarkdownContent onWorkspaceLink={onWorkspaceLink} classifyLink={classifyLink}>{value?.text}</MarkdownContent></article>;
  return <div className="conversation-message-item">{view}<CompletenessNotice completeness={item?.completeness} compact /></div>;
}

export function groupTurnItems(items = []) {
  const groups = [];
  for (const item of items) {
    const kind = messageKind(item);
    if (kind) groups.push({ kind: "message", item });
    else if (groups.at(-1)?.kind === "process") groups.at(-1).items.push(item);
    else groups.push({ kind: "process", items: [item] });
  }
  return groups;
}

export function TurnView({ turn, onStop, stopBusy = false, stopError = "", onWorkspaceLink, classifyLink }) {
  const status = enumTail(turn?.status);
  const groups = groupTurnItems(turn?.items || []);
  const lastProcess = groups.findLastIndex((group) => group.kind === "process");
  return <section className={`conversation-turn turn-${status || "unknown"}`}>
    {turn?.failure && <div className="inline-error">{turn.failure.message || "任务失败"}</div>}
    <CompletenessNotice completeness={turn?.completeness} compact />
    {lastProcess < 0 && <ActivityCard turn={turn} items={[]} onStop={onStop} stopBusy={stopBusy} stopError={stopError} />}
    <div className="conversation-turn-items">{groups.map((group, index) => group.kind === "message"
      ? <ItemView item={group.item} onWorkspaceLink={onWorkspaceLink} classifyLink={classifyLink} key={group.item.itemId || group.item.item_id || `message-${index}`} />
      : <ActivityCard turn={turn} items={group.items} onStop={index === lastProcess ? onStop : undefined} stopBusy={stopBusy} stopError={index === lastProcess ? stopError : ""} key={`process-${index}`} />)}</div>
  </section>;
}

export function Timeline({ history, activeTurn, onStop, stopBusy = false, stopError = "", onWorkspaceLink, classifyLink }) {
  const turns = history?.turns || [];
  const activeId = activeTurn?.turnId || activeTurn?.turn_id;
  const visible = activeId ? turns.filter((turn) => (turn.turnId || turn.turn_id) !== activeId) : turns;
  const incomplete = history?.historyComplete === false || history?.history_complete === false;
  const nextPageToken = history?.nextPageToken || history?.next_page_token || history?.page?.nextPageToken || history?.page?.next_page_token;
  const notices = <>{history?.error && <div className="inline-error" role="alert">历史记录加载失败：{history.error}</div>}<CompletenessNotice completeness={history?.completeness} />{incomplete && <div className="timeline-notice">历史记录不完整，部分较早内容可能未导入。</div>}{nextPageToken && <div className="timeline-notice">还有更早的历史记录尚未加载。</div>}</>;
  if (!visible.length && !activeTurn) return <div className="timeline">{notices}<div className="timeline-empty"><div className="empty-orb"><Sparkle size={24} weight="duotone" /></div><h2>从一个任务开始</h2><p>描述你希望 Codex 在项目中完成的工作。</p></div></div>;
  return <div className="timeline">{notices}{visible.map((turn, index) => <TurnView turn={turn} onWorkspaceLink={onWorkspaceLink} classifyLink={classifyLink} key={turn.turnId || turn.turn_id || index} />)}{activeTurn && <TurnView turn={activeTurn} onStop={onStop} stopBusy={stopBusy} stopError={stopError} onWorkspaceLink={onWorkspaceLink} classifyLink={classifyLink} />}</div>;
}
