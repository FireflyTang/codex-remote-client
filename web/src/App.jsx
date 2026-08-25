import React, { useCallback, useEffect, useMemo, useRef, useState, useSyncExternalStore } from "react";
import { CaretLeft, CaretRight, ChatsCircle, FolderOpen, PaperPlaneRight, Plus, SignOut, StopCircle, TerminalWindow, WifiHigh, WifiSlash } from "@phosphor-icons/react";
import ContextPanel, { CompletenessNotice } from "./components/ContextPanel.jsx";
import { LifecycleDialog, OpenProjectDialog } from "./components/Dialogs.jsx";
import { PendingRequests } from "./components/Requests.jsx";
import SessionRail from "./components/SessionRail.jsx";
import { Timeline } from "./components/Timeline.jsx";
import "./style.css";
import "./layout-polish.css";

const tail = (value) => String(value || "").toLowerCase().split("_").at(-1);
const connectedStatus = (status) => ["connected", "ready"].includes(tail(status));
const liveCodexStatus = (status) => ["running", "approval", "input", "interrupting"].includes(tail(status));

function useController(controller) {
  return useSyncExternalStore(controller.subscribe, controller.getState, controller.getState);
}

export function useMediaQuery(query) {
  const [matches, setMatches] = useState(() => globalThis.matchMedia?.(query)?.matches || false);
  useEffect(() => {
    const media = globalThis.matchMedia?.(query);
    if (!media) return undefined;
    const update = () => setMatches(media.matches);
    update(); media.addEventListener?.("change", update);
    return () => media.removeEventListener?.("change", update);
  }, [query]);
  return matches;
}

export function readLayoutPreference(key, fallback = false) {
  try { const stored = globalThis.localStorage?.getItem(key); return stored == null ? fallback : stored === "true"; } catch { return fallback; }
}

export function toggleMobilePanel(current, requested) {
  return current === requested ? "" : requested;
}

export function renewForegroundLease(controller, codexIds) {
  try {
    return Promise.resolve(controller.setForegroundCodexIds?.(codexIds)).catch(() => {});
  } catch {
    return Promise.resolve();
  }
}

export function projectDialogReturnTarget({ isMobile, mobilePanel, source, mobileTrigger }) {
  return isMobile && mobilePanel ? mobileTrigger : source || mobileTrigger || null;
}

export function classifyWorkspaceLink(href, cwd, pageHref = globalThis.location?.href || "http://localhost/") {
  try {
    const url = new URL(href, pageHref); const decoded = decodeURIComponent(url.pathname);
    const segments = decoded.split("/").filter(Boolean);
    if (segments.some((part) => part === "." || part === "..")) return "outside";
    const root = String(cwd || "").replace(/\/+$/, "");
    if (root && (decoded === root || decoded.startsWith(`${root}/`))) return "workspace";
    const current = new URL(pageHref);
    if (url.protocol === "file:" || href.startsWith("/") || url.origin === current.origin) return "outside";
  } catch { return "external"; }
  return "external";
}

export function workspaceRelativePath(href, cwd, pageHref) {
  const pathname = decodeURIComponent(new URL(href, pageHref || globalThis.location?.href || "http://localhost/").pathname);
  return pathname.slice(String(cwd).replace(/\/+$/, "").length).replace(/^\/+/, "");
}

export function TailnetStatus({ connection, onLogin }) {
  const state = tail(connection?.tailnetState);
  const loginURL = connection?.loginURL;
  const meta = {
    running: ["Tailnet 已连接", "running", "现在可以连接 Tailnet 中的 Host。"],
    needslogin: ["需要登录 Tailscale", "attention", "在新页面完成登录后，这里会自动继续连接 Host。"],
    needsmachineauth: ["等待设备批准", "attention", "请在 Tailscale 管理页面批准这台浏览器设备。"],
    starting: ["正在启动 Tailnet", "working", "正在建立浏览器内的 Tailnet 连接。"],
    stopped: ["Tailnet 已停止", "error", "重新连接 Host 会再次启动 Tailnet。"],
    inuseotheruser: ["Tailnet 正被其他用户使用", "error", "请退出其他登录后重试。"],
    nostate: ["准备 Tailnet", "working", "首次连接可能需要完成 Tailscale 登录。"],
  }[state] || [connection?.tailnetState ? `Tailnet：${connection.tailnetState}` : "Tailnet 尚未启动", "idle", "连接 Host 时会启动浏览器内的 Tailnet。"];
  return <section className={`tailnet-status ${meta[1]}`} aria-live="polite"><div className="tailnet-status-copy"><span className="tailnet-dot" /><div><strong>{meta[0]}</strong><small>{meta[2]}</small></div></div>{loginURL && <button className="tailnet-login-button" type="button" onClick={onLogin}>打开 Tailscale 登录</button>}</section>;
}

function ConnectionScreen({ connection, controller }) {
  const [url, setUrl] = useState(connection?.url || localStorage.getItem("codexRemote.hostUrl") || "ws://localhost:8080/connect");
  const [error, setError] = useState("");
  const busy = ["connecting", "reconnecting"].includes(tail(connection?.status));
  const connect = async (event) => { event.preventDefault(); setError(""); try { localStorage.setItem("codexRemote.hostUrl", url); await controller.connect({ url }); } catch (reason) { setError(reason.message || String(reason)); } };
  return <main className="connect-screen"><section className="connect-card"><div className="connect-logo"><TerminalWindow size={27} weight="bold" /></div><p className="eyebrow">CODEX REMOTE</p><h1>连接你的开发机</h1><p>通过 Tailnet 打开 Host 上的 Codex sessions。离开页面不会停止 Host 正在执行的任务。</p><TailnetStatus connection={connection} onLogin={() => controller.openTailnetLogin()} /><form onSubmit={connect}><label>Host WebSocket 地址<input autoFocus value={url} onChange={(event) => setUrl(event.target.value)} placeholder="ws://devbox.example.ts.net/connect" /></label>{(error || connection?.error) && <div className="inline-error">{error || connection.error?.message || String(connection.error)}</div>}<button className="primary connect-button" type="submit" disabled={!url.trim() || busy}>{busy ? connection?.loginURL ? "等待 Tailscale 登录…" : "正在连接…" : "连接 Host"}</button></form>{busy && <small className="connect-hint">保持此页面打开；完成登录后会自动继续连接 Host。</small>}</section></main>;
}

function TopBar({ connection, codex, onDisconnect }) {
  const status = tail(connection?.status); const online = connectedStatus(status);
  return <header className="top-bar"><div className="mobile-brand"><TerminalWindow size={19} />Codex Remote</div><div className="current-title"><strong>{codex?.title || "Codex 工作台"}</strong>{codex?.cwd && <span>{codex.cwd}</span>}</div><div className="connection-pill" data-online={online}>{online ? <WifiHigh size={16} weight="bold" /> : <WifiSlash size={16} />}{online ? (connection?.hostInfo?.name || connection?.host?.name || "Host 已连接") : status === "reconnecting" ? "正在重连" : "连接已断开"}</div><button className="top-action" type="button" onClick={onDisconnect}><SignOut size={16} />断开</button></header>;
}

export function Composer({ controller, codex, draft, connected, activeTurn, onStop, stopBusy = false, stopError = "" }) {
  const id = codex?.codexId || codex?.codex_id;
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const codexStatus = tail(codex?.status);
  const interrupting = codexStatus === "interrupting";
  const running = tail(activeTurn?.status) === "running" || ["running", "approval", "input", "interrupting"].includes(codexStatus);
  const send = async () => { if (!id || !draft.trim() || running || busy) return; setBusy(true); setError(""); try { await controller.startTurn(id, { prompt: draft.trim(), options: {} }); controller.setDraft(id, ""); } catch (reason) { setError(reason.message || String(reason)); } finally { setBusy(false); } };
  return <div className="composer-wrap">{(error || stopError) && <div className="composer-error">{error || `停止失败：${stopError}`}</div>}<div className={`composer ${running ? "composer-running" : ""}`}><textarea aria-label="任务内容" rows="3" value={draft || ""} disabled={!connected || !id || running} placeholder={!id ? "先选择一个 Codex" : running ? "Codex 正在执行当前任务…" : "描述你希望 Codex 完成的任务…"} onChange={(event) => controller.setDraft(id, event.target.value)} onKeyDown={(event) => { if (event.key === "Enter" && (event.metaKey || event.ctrlKey)) { event.preventDefault(); send(); } }} /><div className="composer-foot"><span>{interrupting ? "正在停止当前任务" : running ? "任务执行中，可随时停止" : "Ctrl/⌘ + Enter 发送"}</span>{running ? <button className="stop-button" type="button" disabled={!connected || !id || stopBusy || interrupting} onClick={onStop}><StopCircle size={18} weight="fill" />{stopBusy || interrupting ? "停止中…" : "停止任务"}</button> : <button className="primary send-button" type="button" disabled={!connected || !id || !draft?.trim() || busy} onClick={send}><PaperPlaneRight size={17} weight="fill" />{busy ? "发送中…" : "发送"}</button>}</div></div></div>;
}

export default function App({ controller }) {
  const state = useController(controller);
  const isMobile = useMediaQuery("(max-width: 900px)");
  const [leftCollapsed, setLeftCollapsed] = useState(() => readLayoutPreference("codexRemote.layout.leftCollapsed")); const [rightCollapsed, setRightCollapsed] = useState(() => readLayoutPreference("codexRemote.layout.rightCollapsed")); const [dialog, setDialog] = useState("");
  const [mobilePanel, setMobilePanel] = useState("");
  const sessionsTriggerRef = useRef(null); const contextTriggerRef = useRef(null); const mobileRestoreRef = useRef(null);
  const mobileProjectTriggerRef = useRef(null); const dialogRestoreRef = useRef(null);
  const sessionsCloseRef = useRef(null); const contextCloseRef = useRef(null);
  const [stopBusy, setStopBusy] = useState(false); const [stopError, setStopError] = useState("");
  const [lifecycle, setLifecycle] = useState(null); const [lifecycleBusyId, setLifecycleBusyId] = useState(""); const [lifecycleBusyAction, setLifecycleBusyAction] = useState(""); const [lifecycleError, setLifecycleError] = useState(""); const [lifecycleErrorId, setLifecycleErrorId] = useState(""); const [lifecycleErrorAction, setLifecycleErrorAction] = useState(""); const [lifecycleRefreshError, setLifecycleRefreshError] = useState("");
  const [workspaceLinkPath, setWorkspaceLinkPath] = useState(""); const [workspaceLinkError, setWorkspaceLinkError] = useState("");
  const connection = state.connection || {}; const connected = connectedStatus(connection.status);
  const codexes = state.codexes || []; const selectedId = state.selectedCodexId;
  const codex = codexes.find((item) => (item.codexId || item.codex_id) === selectedId);
  const view = state.viewsByCodex?.[selectedId] || (codex ? { codex } : null);
  const activeTurn = view?.activeTurn || view?.active_turn;
  const history = state.historyByCodex?.[selectedId]; const draft = state.draftsByCodex?.[selectedId] || "";
  const requests = view?.pendingRequests || view?.pending_requests || [];
  useEffect(() => { if (connected && !codexes.length) controller.refreshCodexes().catch?.(() => {}); }, [connected]);
  useEffect(() => { if (!selectedId) return; controller.watchCodex(selectedId).catch?.(() => {}); controller.refreshHistory(selectedId).catch?.(() => {}); return () => { const latest = controller.getState().codexes?.find((item) => (item.codexId || item.codex_id) === selectedId); if (!liveCodexStatus(latest?.status)) controller.unwatchCodex(selectedId).catch?.(() => {}); }; }, [selectedId]);
  useEffect(() => { renewForegroundLease(controller, selectedId ? [selectedId] : []); }, [controller, selectedId]);
  useEffect(() => { setStopBusy(false); setStopError(""); }, [selectedId, activeTurn?.turnId, activeTurn?.turn_id]);
  useEffect(() => { try { localStorage.setItem("codexRemote.layout.leftCollapsed", String(leftCollapsed)); } catch {} }, [leftCollapsed]);
  useEffect(() => { try { localStorage.setItem("codexRemote.layout.rightCollapsed", String(rightCollapsed)); } catch {} }, [rightCollapsed]);
  useEffect(() => {
    if (!isMobile) return;
    if (mobilePanel === "sessions") sessionsCloseRef.current?.focus();
    else if (mobilePanel === "context") contextCloseRef.current?.focus();
    else if (mobileRestoreRef.current) { mobileRestoreRef.current.focus(); mobileRestoreRef.current = null; }
  }, [isMobile, mobilePanel]);
  useEffect(() => {
    if (!dialog && dialogRestoreRef.current) { dialogRestoreRef.current.focus(); dialogRestoreRef.current = null; }
  }, [dialog]);
  useEffect(() => {
    if (!mobilePanel) return undefined;
    const closeOnEscape = (event) => { if (event.key === "Escape") setMobilePanel(""); };
    window.addEventListener("keydown", closeOnEscape);
    return () => window.removeEventListener("keydown", closeOnEscape);
  }, [mobilePanel]);
  useEffect(() => { if (!isMobile && mobilePanel) setMobilePanel(""); }, [isMobile, mobilePanel]);
  const actions = useMemo(() => ({ approval: (approval, decision) => controller.respondApproval({ codexId: selectedId, approvalId: approval.approvalId || approval.approval_id, decision }), input: (request, answers) => controller.respondUserInput({ codexId: selectedId, userInputRequestId: request.userInputRequestId || request.user_input_request_id, answers }) }), [controller, selectedId]);
  const selectCodex = useCallback((codexId) => {
    // The controller has already projected selection/history failures into UI
    // state; consume the event-handler promise so React does not report it as
    // an unhandled rejection as well.
    controller.selectCodex(codexId).catch(() => {});
    setMobilePanel("");
  }, [controller]);
  if (!connected && (tail(connection.status) === "disconnected" || !codexes.length)) return <ConnectionScreen connection={connection} controller={controller} />;
  const stop = async () => { if (stopBusy) return; setStopBusy(true); setStopError(""); try { await controller.interruptTurn(selectedId, activeTurn?.turnId || activeTurn?.turn_id); } catch (reason) { setStopError(reason?.message || String(reason)); } finally { setStopBusy(false); } };
  const openLifecycle = (action, target) => { setLifecycleError(""); setLifecycleErrorId(""); setLifecycleErrorAction(""); setLifecycle({ action, target }); };
  const openWorkspaceLink = async (href) => {
    const kind = classifyWorkspaceLink(href, codex?.cwd); const absolute = (() => { try { return decodeURIComponent(new URL(href, globalThis.location?.href || "http://localhost/").pathname); } catch { return href; } })();
    if (kind !== "workspace") { setWorkspaceLinkError(absolute); return; }
    const relativePath = workspaceRelativePath(href, codex.cwd); setWorkspaceLinkError("");
    setWorkspaceLinkPath(relativePath);
  };
  const copyWorkspaceLinkError = () => { if (workspaceLinkError) globalThis.navigator?.clipboard?.writeText?.(workspaceLinkError).catch?.(() => {}); };
  const runLifecycle = async (action, operation) => { const codexId = lifecycle?.target?.codexId || lifecycle?.target?.codex_id; if (!codexId || lifecycleBusyId) return; setLifecycleBusyId(codexId); setLifecycleBusyAction(action); setLifecycleError(""); setLifecycleErrorId(""); setLifecycleErrorAction(""); setLifecycleRefreshError(""); try { await operation(codexId); setLifecycle(null); controller.refreshCodexes().catch((reason) => setLifecycleRefreshError(reason?.message || String(reason))); } catch (reason) { setLifecycleErrorId(codexId); setLifecycleErrorAction(action); setLifecycleError(reason?.message || String(reason)); } finally { setLifecycleBusyId(""); setLifecycleBusyAction(""); } };
  const toggleMobile = (panel, trigger) => { mobileRestoreRef.current = trigger; setMobilePanel((value) => toggleMobilePanel(value, panel)); };
  const openProject = (event) => {
    dialogRestoreRef.current = projectDialogReturnTarget({ isMobile, mobilePanel, source: event?.currentTarget, mobileTrigger: mobileProjectTriggerRef.current });
    // Drawer-to-dialog is a focus handoff, not a normal drawer close. Let the
    // dialog's autofocus win instead of restoring focus behind the modal.
    mobileRestoreRef.current = null;
    setMobilePanel(""); setDialog("open-project");
  };
  const sessionsHidden = isMobile ? mobilePanel !== "sessions" : leftCollapsed;
  const contextHidden = isMobile ? mobilePanel !== "context" : rightCollapsed;
  return <div className="app-shell">
    <nav className="mobile-toolrail" aria-label="移动端工具栏"><div className="mobile-toolrail-mark"><TerminalWindow size={23} weight="bold" /></div><button ref={sessionsTriggerRef} type="button" aria-label="打开会话栏" aria-controls="session-panel" aria-expanded={mobilePanel === "sessions"} onClick={(event) => toggleMobile("sessions", event.currentTarget)}><ChatsCircle size={23} /></button><button ref={mobileProjectTriggerRef} type="button" aria-label="打开项目" onClick={openProject}><Plus size={23} /></button><button ref={contextTriggerRef} type="button" aria-label="打开项目面板" aria-controls="context-panel" aria-expanded={mobilePanel === "context"} onClick={(event) => toggleMobile("context", event.currentTarget)}><FolderOpen size={23} /></button></nav>
    <SessionRail codexes={codexes} selectedId={selectedId} collapsed={leftCollapsed} mobileOpen={mobilePanel === "sessions"} hidden={sessionsHidden} closeButtonRef={sessionsCloseRef} onSelect={selectCodex} onOpenProject={openProject} onMobileClose={() => setMobilePanel("")} onRename={(target) => openLifecycle("rename", target)} onArchive={(target) => openLifecycle("archive", target)} onForget={(target) => openLifecycle("forget", target)} busyId={lifecycleBusyId} busyAction={lifecycleBusyAction} error={lifecycleError} errorId={lifecycleErrorId} errorAction={lifecycleErrorAction} refreshError={lifecycleRefreshError} />
    <button className={`edge-toggle left-edge-toggle ${leftCollapsed ? "is-collapsed" : ""}`} type="button" aria-label={leftCollapsed ? "展开会话栏" : "收起会话栏"} aria-controls="session-panel" aria-expanded={!leftCollapsed} onClick={() => setLeftCollapsed((value) => !value)}>{leftCollapsed ? <CaretRight size={15} /> : <CaretLeft size={15} />}</button>
    <main className="workspace" inert={isMobile && Boolean(mobilePanel)} aria-hidden={isMobile && Boolean(mobilePanel)}><TopBar connection={connection} codex={codex} onDisconnect={controller.disconnect} /><div className="conversation-scroll">{connection.error && <div className="connection-banner">连接不稳定，Host 上的任务仍会继续。<button type="button" onClick={() => controller.connect({ url: connection.url })}>重新连接</button></div>}{workspaceLinkError && <div className="connection-banner workspace-link-error" role="alert">文件不在当前项目中：<code>{workspaceLinkError}</code><button type="button" onClick={copyWorkspaceLinkError}>复制路径</button></div>}<CompletenessNotice completeness={view?.completeness} /><Timeline history={history} activeTurn={activeTurn} onStop={stop} stopBusy={stopBusy} stopError={stopError} onWorkspaceLink={openWorkspaceLink} classifyLink={(href) => classifyWorkspaceLink(href, codex?.cwd)} /><PendingRequests requests={requests} disabled={!connected} onApproval={actions.approval} onUserInput={actions.input} /></div><Composer controller={controller} codex={codex} draft={draft} connected={connected} activeTurn={activeTurn} onStop={stop} stopBusy={stopBusy} stopError={stopError} /></main>
    <button className={`edge-toggle right-edge-toggle ${rightCollapsed ? "is-collapsed" : ""}`} type="button" aria-label={rightCollapsed ? "展开项目面板" : "收起项目面板"} aria-controls="context-panel" aria-expanded={!rightCollapsed} onClick={() => setRightCollapsed((value) => !value)}>{rightCollapsed ? <CaretLeft size={15} /> : <CaretRight size={15} />}</button>
    <ContextPanel view={view} workspace={state.workspaceByCodex?.[selectedId]} workspaceCapabilities={connection.serverHello?.capabilities?.workspace} controller={controller} collapsed={rightCollapsed} mobileOpen={mobilePanel === "context"} hidden={contextHidden} closeButtonRef={contextCloseRef} onMobileClose={() => setMobilePanel("")} requestedPath={workspaceLinkPath} onRequestedPathHandled={() => setWorkspaceLinkPath("")} />
    {mobilePanel && <button className="drawer-backdrop" type="button" aria-label="关闭移动面板" onClick={() => setMobilePanel("")} />}
    {dialog === "open-project" && <OpenProjectDialog controller={controller} onClose={() => setDialog("")} />}
    {lifecycle && <LifecycleDialog action={lifecycle.action} codex={lifecycle.target} busy={Boolean(lifecycleBusyId)} error={lifecycleError} onClose={() => setLifecycle(null)} onRename={(title) => runLifecycle("rename", (codexId) => controller.renameCodex(codexId, title))} onArchive={() => runLifecycle("archive", (codexId) => controller.unmanageCodex(codexId))} onForget={() => runLifecycle("forget", (codexId) => controller.forgetCodex(codexId))} />}
  </div>;
}
