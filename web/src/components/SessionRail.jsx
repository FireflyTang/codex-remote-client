import React, { useEffect, useRef, useState } from "react";
import { Archive, ClockCountdown, PencilSimple, Plus, TerminalWindow, Trash, X } from "@phosphor-icons/react";

const tail = (value) => String(value || "").toLowerCase().split("_").at(-1);
const statusMeta = (status) => ({ running: ["运行中", "running"], approval: ["等待批准", "attention"], input: ["等待回答", "attention"], interrupting: ["正在停止", "running"], error: ["执行失败", "error"], unavailable: ["不可用", "error"], idle: ["待命", "idle"] })[tail(status)] || ["待命", "idle"];
const relativeTime = (value) => { const timestamp = Number(value); if (!timestamp) return ""; const seconds = Math.max(0, Math.floor((Date.now() - timestamp) / 1000)); if (seconds < 60) return "刚刚"; if (seconds < 3600) return `${Math.floor(seconds / 60)} 分钟前`; if (seconds < 86400) return `${Math.floor(seconds / 3600)} 小时前`; return `${Math.floor(seconds / 86400)} 天前`; };
const untilTime = (value) => { const seconds = Math.floor((Number(value) - Date.now()) / 1000); if (!Number.isFinite(seconds) || seconds <= 0) return "已到期"; if (seconds < 60) return "不到 1 分钟后"; if (seconds < 3600) return `${Math.ceil(seconds / 60)} 分钟后`; if (seconds < 86400) return `${Math.ceil(seconds / 3600)} 小时后`; return `${Math.ceil(seconds / 86400)} 天后`; };
const managementMeta = (codex) => {
  const state = String(codex?.managementState || codex?.management_state || codex?.management?.state || codex?.management || "").toUpperCase();
  const expiresAt = Number(codex?.managedUntilUnixMs || codex?.managed_until_unix_ms || codex?.management?.expiresAtUnixMs || codex?.management?.expires_at_unix_ms || 0);
  if (state === "MANAGEMENT_STATE_UNMANAGED" || state === "UNMANAGED") return ["休眠", "unmanaged", "发送新任务会自动唤醒"];
  if (state === "MANAGEMENT_STATE_EXPIRING_SOON" || state === "EXPIRING_SOON") return ["即将休眠", "expiring", expiresAt ? `到期 ${untilTime(expiresAt)}` : "请继续使用以续期"];
  return ["已唤醒", "managed", expiresAt ? `到期 ${untilTime(expiresAt)}` : "Host 正在保留此会话"];
};
export const isOutsideSessionMenu = (menuElement, target) => !menuElement?.contains(target);
export const runSessionMenuAction = (closeMenu, callback, codex) => { closeMenu(); callback?.(codex); };

export default function SessionRail({ codexes = [], selectedId, collapsed, mobileOpen, hidden = false, closeButtonRef, onSelect, onOpenProject, onMobileClose, onRename, onArchive, onForget, busyId = "", busyAction = "", error = "", errorId = "", errorAction = "", refreshError = "" }) {
  const [menu, setMenu] = useState(null);
  const menuRef = useRef(null);
  const sorted = [...codexes].sort((a, b) => Number(b.lastActivityAtUnixMs || b.last_activity_at_unix_ms || 0) - Number(a.lastActivityAtUnixMs || a.last_activity_at_unix_ms || 0));
  const closeMenu = () => setMenu(null);
  useEffect(() => {
    if (!menu) return undefined;
    const closeOnPointer = (event) => { if (isOutsideSessionMenu(menuRef.current, event.target)) closeMenu(); };
    document.addEventListener("pointerdown", closeOnPointer);
    return () => document.removeEventListener("pointerdown", closeOnPointer);
  }, [menu]);
  const openMenu = (event, codex, fromPointer = false) => {
    event.preventDefault(); event.stopPropagation();
    const rect = event.currentTarget?.getBoundingClientRect?.();
    const x = fromPointer ? event.clientX : rect?.right || 0; const y = fromPointer ? event.clientY : rect?.bottom || 0;
    setMenu((current) => current?.id === (codex.codexId || codex.codex_id) ? null : { codex, id: codex.codexId || codex.codex_id, left: Math.max(8, Math.min(x, (globalThis.innerWidth || x) - 196)), top: Math.max(8, Math.min(y, (globalThis.innerHeight || y) - 152)) });
  };
  const invoke = (callback, codex) => runSessionMenuAction(closeMenu, callback, codex);
  return <aside id="session-panel" className={`session-rail ${collapsed ? "collapsed" : ""} ${mobileOpen ? "mobile-open" : ""}`} aria-label="Codex 会话栏" aria-hidden={hidden} inert={hidden}>
    <header className="brand"><div className="brand-mark"><TerminalWindow size={20} weight="bold" /></div><div className="brand-copy"><strong>Codex Remote</strong><small>个人工作台</small></div><button ref={closeButtonRef} className="icon-button drawer-close" type="button" aria-label="关闭会话栏" onClick={onMobileClose}><X size={19} /></button></header>
    <div className="rail-actions"><button className="primary open-project-button" type="button" onClick={onOpenProject}><Plus size={17} weight="bold" />打开项目</button></div>
    <nav className="session-list" aria-label="Codex 会话">{refreshError && <div className="management-error" role="status">会话列表刷新失败：{refreshError}</div>}{sorted.map((codex) => { const id = codex.codexId || codex.codex_id; const [label, tone] = statusMeta(codex.status); const [management, managementTone, managementHint] = managementMeta(codex); const sleeping = managementTone === "unmanaged"; const rowBusy = busyId === id; const primaryLabel = sleeping ? management : label; const primaryTone = sleeping ? managementTone : tone; return <div className={`session-entry ${selectedId === id ? "selected" : ""}`} key={id} onContextMenu={(event) => !rowBusy && openMenu(event, codex, true)}><button type="button" className="session-row" onClick={() => onSelect(id)}><span className={`session-indicator ${primaryTone}`} /><span className="session-copy"><strong>{codex.title || codex.cwd?.split("/").filter(Boolean).at(-1) || "未命名 Codex"}</strong><small title={codex.cwd}>{codex.cwd || id}</small></span><span className={`session-state ${primaryTone}`}>{primaryLabel}<small>{relativeTime(codex.lastActivityAtUnixMs || codex.last_activity_at_unix_ms)}</small></span></button>{!sleeping && <div className={`management-state ${managementTone}`} title={managementHint}><ClockCountdown size={13} /> <span>{management}</span>{rowBusy && <small>{busyAction === "archive" ? "休眠中…" : "处理中…"}</small>}</div>}{errorId === id && error && <div className="management-error" role="alert">{errorAction === "rename" ? "重命名" : errorAction === "forget" ? "忘记记录" : "休眠"}失败：{error}</div>}{menu?.id === id && <div ref={menuRef} className="session-context-menu" style={{ left: menu.left, top: menu.top }}><button type="button" onClick={() => invoke(onRename, codex)}><PencilSimple size={15} />重命名</button>{!sleeping && <button type="button" onClick={() => invoke(onArchive, codex)}><Archive size={15} />休眠</button>}{sleeping && <button className="forget-button" type="button" onClick={() => invoke(onForget, codex)}><Trash size={15} />忘记记录</button>}</div>}</div>; })}{!sorted.length && <div className="rail-empty">还没有 Codex<br />打开一个项目开始使用</div>}</nav>
  </aside>;
}
