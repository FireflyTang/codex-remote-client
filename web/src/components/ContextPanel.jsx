import React, { useState } from "react";
import { Files, FolderOpen, Pulse, Warning, X } from "@phosphor-icons/react";

const tail = (value) => String(value || "").toLowerCase().split("_").at(-1);
const FORMAL_WARNING_CODES = new Set([
  "WARNING_CODE_LIVE_SESSION_CONCURRENCY_RISK",
  "WARNING_CODE_HISTORY_IMPORT_INCOMPLETE",
  "WARNING_CODE_AUDIT_DEGRADED",
  "WARNING_CODE_RUNTIME_RESTARTED",
]);
const NOISY_UNMAPPED_WARNING = /^unmapped app-server event (?:mcpserver\/startupstatus\/updated|thread\/goal\/cleared):/i;
const UNMAPPED_APP_SERVER_EVENT = /^unmapped app-server event ([^:]+):\s*([\s\S]*)$/i;

function parsedUnmappedEvent(message) {
  const match = UNMAPPED_APP_SERVER_EVENT.exec(message);
  if (!match) return null;
  try {
    const payload = JSON.parse(match[2]);
    return payload && typeof payload === "object"
      ? { method: match[1].toLowerCase(), payload }
      : null;
  } catch {
    return null;
  }
}

export function isRoutineUnmappedAppServerWarning(message) {
  if (NOISY_UNMAPPED_WARNING.test(message)) return true;
  const match = UNMAPPED_APP_SERVER_EVENT.exec(message);
  if (!match) return false;
  const method = match[1].toLowerCase();
  if (method === "thread/tokenusage/updated") return true;
  if (method !== "hook/started" && method !== "hook/completed") return false;

  const event = parsedUnmappedEvent(message);
  const run = event?.payload?.run;
  if (!run || typeof run !== "object") return false;
  if (method === "hook/started") return run.status === "running";
  return (
    run.status === "completed" &&
    !run.error &&
    !run.failureReason
  );
}

export function visibleWarnings(warnings) {
  const seen = new Set();
  const visible = [];
  for (const warning of warnings) {
    const code = warning?.code || "";
    const message = warning?.message || String(warning);
    if (!FORMAL_WARNING_CODES.has(code) && isRoutineUnmappedAppServerWarning(message)) continue;
    const key = JSON.stringify([code, message]);
    if (seen.has(key)) continue;
    seen.add(key);
    visible.push({ key, message });
  }
  return visible;
}

export function CompletenessNotice({ completeness, compact = false }) {
  const incomplete = Boolean(completeness?.incomplete);
  const truncated = Boolean(completeness?.truncated);
  if (!incomplete && !truncated) return null;
  return <div className={`completeness-notice ${compact ? "compact" : ""}`} role="status"><strong>{[incomplete && "内容不完整", truncated && "输出已截断"].filter(Boolean).join(" · ")}</strong>{completeness?.reason && <span>{completeness.reason}</span>}</div>;
}

export function ProjectFilesPlaceholder({ cwd }) {
  return <div className="context-body project-files-placeholder"><div className="placeholder-file-icon"><FolderOpen size={24} weight="duotone" /></div><h3>项目文件</h3><code title={cwd}>{cwd}</code><p>当前 Host 协议尚未提供文件列表和文件读取接口。</p><small>接口接入后将在此浏览项目文件。</small></div>;
}

export default function ContextPanel({ view, collapsed, mobileOpen, hidden = false, closeButtonRef, onMobileClose }) {
  const [tab, setTab] = useState("context");
  const codex = view?.codex; const turn = view?.activeTurn || view?.active_turn; const requests = view?.pendingRequests || view?.pending_requests || []; const files = [];
  (turn?.items || []).forEach((item) => (item.fileChange || item.file_change)?.changes?.forEach((change) => files.push(change)));
  const warnings = visibleWarnings(codex?.warnings || []);
  return <aside id="context-panel" className={`context-panel ${collapsed ? "collapsed" : ""} ${mobileOpen ? "mobile-open" : ""}`} aria-label="项目面板" aria-hidden={hidden} inert={hidden}><header><strong>项目</strong><button ref={closeButtonRef} className="icon-button drawer-close" type="button" aria-label="关闭项目面板" onClick={onMobileClose}><X size={19} /></button></header><div className="context-tabs" role="tablist" aria-label="项目信息"><button type="button" role="tab" aria-selected={tab === "files"} onClick={() => setTab("files")}><Files size={15} />项目文件</button><button type="button" role="tab" aria-selected={tab === "context"} onClick={() => setTab("context")}><Pulse size={15} />任务上下文</button></div>{!codex ? <div className="context-empty">选择一个 Codex 查看项目信息</div> : tab === "files" ? <ProjectFilesPlaceholder cwd={codex.cwd} /> : <div className="context-body"><CompletenessNotice completeness={view?.completeness} compact /><section><h3>工作目录</h3><code title={codex.cwd}>{codex.cwd}</code></section><section className="facts"><div><span>状态</span><strong>{tail(codex.status) || "未知"}</strong></div><div><span>待处理</span><strong>{requests.length}</strong></div></section>{files.length > 0 && <section><h3>本轮修改</h3><ul className="context-files">{files.map((file, index) => <li key={`${file.path}-${index}`}><span>{tail(file.kind).slice(0, 1).toUpperCase() || "M"}</span>{file.path || file.newPath || file.new_path}</li>)}</ul></section>}{warnings.length > 0 && <section><h3>提醒</h3>{warnings.map((warning) => <div className="warning-note" key={warning.key}><Warning size={15} weight="fill" />{warning.message}</div>)}</section>}<section><h3>标识</h3><code className="id-code">{codex.codexId || codex.codex_id}</code></section></div>}</aside>;
}
