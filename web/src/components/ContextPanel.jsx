import React from "react";

const tail = (value) => String(value || "").toLowerCase().split("_").at(-1);
export function CompletenessNotice({ completeness, compact = false }) {
  const incomplete = Boolean(completeness?.incomplete);
  const truncated = Boolean(completeness?.truncated);
  if (!incomplete && !truncated) return null;
  return <div className={`completeness-notice ${compact ? "compact" : ""}`} role="status"><strong>{[incomplete && "内容不完整", truncated && "输出已截断"].filter(Boolean).join(" · ")}</strong>{completeness?.reason && <span>{completeness.reason}</span>}</div>;
}

export default function ContextPanel({ view, collapsed, onToggle }) {
  const codex = view?.codex; const turn = view?.activeTurn || view?.active_turn; const requests = view?.pendingRequests || view?.pending_requests || []; const files = [];
  (turn?.items || []).forEach((item) => (item.fileChange || item.file_change)?.changes?.forEach((change) => files.push(change)));
  const warnings = codex?.warnings || [];
  if (collapsed) return <aside className="context-panel collapsed"><button className="icon-button" aria-label="展开任务上下文" onClick={onToggle}>‹</button></aside>;
  return <aside className="context-panel"><header><strong>当前任务</strong><button className="icon-button" aria-label="收起任务上下文" onClick={onToggle}>›</button></header>{!codex ? <div className="context-empty">选择一个 Codex 查看上下文</div> : <div className="context-body"><CompletenessNotice completeness={view?.completeness} compact /><section><h3>工作目录</h3><code title={codex.cwd}>{codex.cwd}</code></section><section className="facts"><div><span>状态</span><strong>{tail(codex.status) || "未知"}</strong></div><div><span>待处理</span><strong>{requests.length}</strong></div></section>{files.length > 0 && <section><h3>本轮修改</h3><ul className="context-files">{files.map((file, index) => <li key={`${file.path}-${index}`}><span>{tail(file.kind).slice(0, 1).toUpperCase() || "M"}</span>{file.path || file.newPath || file.new_path}</li>)}</ul></section>}{warnings.length > 0 && <section><h3>提醒</h3>{warnings.map((warning, index) => <div className="warning-note" key={index}>⚠ {warning.message || String(warning)}</div>)}</section>}<section><h3>标识</h3><code className="id-code">{codex.codexId || codex.codex_id}</code></section></div>}</aside>;
}
