import React from "react";
import { Plus, TerminalWindow, X } from "@phosphor-icons/react";

const tail = (value) => String(value || "").toLowerCase().split("_").at(-1);
const statusMeta = (status) => ({ running: ["运行中", "running"], approval: ["等待批准", "attention"], input: ["等待回答", "attention"], interrupting: ["正在停止", "running"], error: ["执行失败", "error"], unavailable: ["不可用", "error"], idle: ["待命", "idle"] })[tail(status)] || ["待命", "idle"];
const relativeTime = (value) => { const timestamp = Number(value); if (!timestamp) return ""; const seconds = Math.max(0, Math.floor((Date.now() - timestamp) / 1000)); if (seconds < 60) return "刚刚"; if (seconds < 3600) return `${Math.floor(seconds / 60)} 分钟前`; if (seconds < 86400) return `${Math.floor(seconds / 3600)} 小时前`; return `${Math.floor(seconds / 86400)} 天前`; };

export default function SessionRail({ codexes = [], selectedId, collapsed, mobileOpen, hidden = false, closeButtonRef, onSelect, onOpenProject, onMobileClose }) {
  const sorted = [...codexes].sort((a, b) => Number(b.lastActivityAtUnixMs || b.last_activity_at_unix_ms || 0) - Number(a.lastActivityAtUnixMs || a.last_activity_at_unix_ms || 0));
  return <aside id="session-panel" className={`session-rail ${collapsed ? "collapsed" : ""} ${mobileOpen ? "mobile-open" : ""}`} aria-label="Codex 会话栏" aria-hidden={hidden} inert={hidden}>
    <header className="brand"><div className="brand-mark"><TerminalWindow size={20} weight="bold" /></div><div className="brand-copy"><strong>Codex Remote</strong><small>个人工作台</small></div><button ref={closeButtonRef} className="icon-button drawer-close" type="button" aria-label="关闭会话栏" onClick={onMobileClose}><X size={19} /></button></header>
    <div className="rail-actions"><button className="primary open-project-button" type="button" onClick={onOpenProject}><Plus size={17} weight="bold" />打开项目</button></div>
    <nav className="session-list" aria-label="Codex 会话">{sorted.map((codex) => { const id = codex.codexId || codex.codex_id; const [label, tone] = statusMeta(codex.status); return <button type="button" className={`session-row ${selectedId === id ? "selected" : ""}`} key={id} onClick={() => onSelect(id)}><span className={`session-indicator ${tone}`} /><span className="session-copy"><strong>{codex.title || codex.cwd?.split("/").filter(Boolean).at(-1) || "未命名 Codex"}</strong><small title={codex.cwd}>{codex.cwd || id}</small></span><span className={`session-state ${tone}`}>{label}<small>{relativeTime(codex.lastActivityAtUnixMs || codex.last_activity_at_unix_ms)}</small></span></button>; })}{!sorted.length && <div className="rail-empty">还没有 Codex<br />打开一个项目开始使用</div>}</nav>
  </aside>;
}
