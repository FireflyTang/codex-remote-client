import React, { useEffect, useMemo, useState, useSyncExternalStore } from "react";
import ContextPanel, { CompletenessNotice } from "./components/ContextPanel.jsx";
import { CreateDialog, ImportDialog } from "./components/Dialogs.jsx";
import { PendingRequests } from "./components/Requests.jsx";
import SessionRail from "./components/SessionRail.jsx";
import { Timeline } from "./components/Timeline.jsx";
import "./style.css";

const tail = (value) => String(value || "").toLowerCase().split("_").at(-1);
const connectedStatus = (status) => ["connected", "ready"].includes(tail(status));
const liveCodexStatus = (status) => ["running", "approval", "input", "interrupting"].includes(tail(status));

function useController(controller) {
  return useSyncExternalStore(controller.subscribe, controller.getState, controller.getState);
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
  return <main className="connect-screen"><section className="connect-card"><div className="connect-logo">C</div><p className="eyebrow">CODEX REMOTE</p><h1>连接你的开发机</h1><p>通过 Tailnet 打开 Host 上的 Codex sessions。离开页面不会停止 Host 正在执行的任务。</p><TailnetStatus connection={connection} onLogin={() => controller.openTailnetLogin()} /><form onSubmit={connect}><label>Host WebSocket 地址<input autoFocus value={url} onChange={(event) => setUrl(event.target.value)} placeholder="ws://devbox.example.ts.net/connect" /></label>{(error || connection?.error) && <div className="inline-error">{error || connection.error?.message || String(connection.error)}</div>}<button className="primary connect-button" type="submit" disabled={!url.trim() || busy}>{busy ? connection?.loginURL ? "等待 Tailscale 登录…" : "正在连接…" : "连接 Host"}</button></form>{busy && <small className="connect-hint">保持此页面打开；完成登录后会自动继续连接 Host。</small>}</section></main>;
}

function TopBar({ connection, codex, onDisconnect }) {
  const status = tail(connection?.status); const online = connectedStatus(status);
  return <header className="top-bar"><div className="mobile-brand">Codex Remote</div><div className="current-title"><strong>{codex?.title || "Codex 工作台"}</strong>{codex?.cwd && <span>{codex.cwd}</span>}</div><div className="connection-pill" data-online={online}><span />{online ? (connection?.hostInfo?.name || connection?.host?.name || "Host 已连接") : status === "reconnecting" ? "正在重连" : "连接已断开"}</div><button className="top-action" type="button" onClick={onDisconnect}>断开</button></header>;
}

function Composer({ controller, codex, draft, connected, activeTurn }) {
  const id = codex?.codexId || codex?.codex_id;
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const running = tail(activeTurn?.status) === "running" || tail(codex?.status) === "running" || tail(codex?.status) === "approval" || tail(codex?.status) === "input";
  const send = async () => { if (!id || !draft.trim() || running || busy) return; setBusy(true); setError(""); try { await controller.startTurn(id, { prompt: draft.trim(), options: {} }); controller.setDraft(id, ""); } catch (reason) { setError(reason.message || String(reason)); } finally { setBusy(false); } };
  return <div className="composer-wrap">{error && <div className="composer-error">{error}</div>}<div className="composer"><textarea aria-label="任务内容" rows="3" value={draft || ""} disabled={!connected || !id || running} placeholder={!id ? "先选择一个 Codex" : running ? "Codex 正在执行当前任务…" : "描述你希望 Codex 完成的任务…"} onChange={(event) => controller.setDraft(id, event.target.value)} onKeyDown={(event) => { if (event.key === "Enter" && (event.metaKey || event.ctrlKey)) { event.preventDefault(); send(); } }} /><div className="composer-foot"><span>{running ? "任务执行期间不能发送下一条" : "Ctrl/⌘ + Enter 发送"}</span><button className="primary send-button" type="button" disabled={!connected || !id || !draft?.trim() || running || busy} onClick={send}>{busy ? "发送中…" : "发送"}</button></div></div></div>;
}

export default function App({ controller }) {
  const state = useController(controller);
  const [leftCollapsed, setLeftCollapsed] = useState(false); const [rightCollapsed, setRightCollapsed] = useState(false); const [dialog, setDialog] = useState("");
  const [stopBusy, setStopBusy] = useState(false); const [stopError, setStopError] = useState("");
  const connection = state.connection || {}; const connected = connectedStatus(connection.status);
  const codexes = state.codexes || []; const selectedId = state.selectedCodexId;
  const codex = codexes.find((item) => (item.codexId || item.codex_id) === selectedId);
  const view = state.viewsByCodex?.[selectedId] || (codex ? { codex } : null);
  const activeTurn = view?.activeTurn || view?.active_turn;
  const history = state.historyByCodex?.[selectedId]; const draft = state.draftsByCodex?.[selectedId] || "";
  const requests = view?.pendingRequests || view?.pending_requests || [];
  useEffect(() => { if (connected && !codexes.length) controller.refreshCodexes().catch?.(() => {}); }, [connected]);
  useEffect(() => { if (!selectedId) return; controller.watchCodex(selectedId).catch?.(() => {}); controller.refreshHistory(selectedId).catch?.(() => {}); return () => { const latest = controller.getState().codexes?.find((item) => (item.codexId || item.codex_id) === selectedId); if (!liveCodexStatus(latest?.status)) controller.unwatchCodex(selectedId).catch?.(() => {}); }; }, [selectedId]);
  useEffect(() => { setStopBusy(false); setStopError(""); }, [selectedId, activeTurn?.turnId, activeTurn?.turn_id]);
  const actions = useMemo(() => ({ approval: (approval, decision) => controller.respondApproval({ codexId: selectedId, approvalId: approval.approvalId || approval.approval_id, decision }), input: (request, answers) => controller.respondUserInput({ codexId: selectedId, userInputRequestId: request.userInputRequestId || request.user_input_request_id, answers }) }), [controller, selectedId]);
  if (!connected && (tail(connection.status) === "disconnected" || !codexes.length)) return <ConnectionScreen connection={connection} controller={controller} />;
  const stop = async () => { if (stopBusy) return; setStopBusy(true); setStopError(""); try { await controller.interruptTurn(selectedId, activeTurn?.turnId || activeTurn?.turn_id); } catch (reason) { setStopError(reason?.message || String(reason)); } finally { setStopBusy(false); } };
  return <div className="app-shell"><SessionRail codexes={codexes} selectedId={selectedId} collapsed={leftCollapsed} onToggle={() => setLeftCollapsed((value) => !value)} onSelect={controller.selectCodex} onCreate={() => setDialog("create")} onImport={() => setDialog("import")} /><main className="workspace"><TopBar connection={connection} codex={codex} onDisconnect={controller.disconnect} /><div className="conversation-scroll">{connection.error && <div className="connection-banner">连接不稳定，Host 上的任务仍会继续。<button type="button" onClick={() => controller.connect({ url: connection.url })}>重新连接</button></div>}<CompletenessNotice completeness={view?.completeness} /><Timeline history={history} activeTurn={activeTurn} onStop={stop} stopBusy={stopBusy} stopError={stopError} /><PendingRequests requests={requests} disabled={!connected} onApproval={actions.approval} onUserInput={actions.input} /></div><Composer controller={controller} codex={codex} draft={draft} connected={connected} activeTurn={activeTurn} /></main><ContextPanel view={view} collapsed={rightCollapsed} onToggle={() => setRightCollapsed((value) => !value)} />{dialog === "create" && <CreateDialog controller={controller} onClose={() => setDialog("")} />}{dialog === "import" && <ImportDialog controller={controller} onClose={() => setDialog("")} />}</div>;
}
