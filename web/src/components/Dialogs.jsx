import React, { useEffect, useMemo, useRef, useState } from "react";

export function Dialog({ title, onClose, children }) {
  useEffect(() => { const onKey = (event) => event.key === "Escape" && onClose(); window.addEventListener("keydown", onKey); return () => window.removeEventListener("keydown", onKey); }, [onClose]);
  return <div className="modal-backdrop" role="presentation" onMouseDown={(event) => event.target === event.currentTarget && onClose()}><section className="modal open-project-modal" role="dialog" aria-modal="true" aria-label={title}><header><h2>{title}</h2><button className="icon-button" type="button" aria-label="关闭" onClick={onClose}>×</button></header>{children}</section></div>;
}

export function LifecycleDialog({ action, codex, busy = false, error = "", onClose, onRename, onArchive, onForget }) {
  const [title, setTitle] = useState(codex?.title || "");
  const isRename = action === "rename";
  const isForget = action === "forget";
  const submit = async (event) => {
    event.preventDefault();
    if (busy) return;
    if (isRename) await onRename?.(title.trim());
    else if (isForget) await onForget?.();
    else await onArchive?.();
  };
  const heading = isRename ? "重命名 Codex" : isForget ? "忘记 Host 记录" : "休眠 Codex";
  return <Dialog title={heading} onClose={() => !busy && onClose?.()}>
    <form className="dialog-form lifecycle-dialog" onSubmit={submit}>
      {isRename ? <label>标题<input autoFocus value={title} maxLength="200" onChange={(event) => setTitle(event.target.value)} placeholder="输入 Codex 标题" /></label>
        : isForget ? <><p className="dialog-intro">将从这个 Host 的会话列表移除此 Codex 记录。</p><div className="lifecycle-warning"><strong>不会删除 native session 或工作目录。</strong><span>之后重新导入同一个 native session 时，Host 会创建一个新的 codex_id。</span></div></>
        : <><p className="dialog-intro">休眠会停止 Host 对此 Codex 的自动管理和保留。</p><div className="lifecycle-note"><strong>这项操作可恢复。</strong><span>发送新任务会自动唤醒。</span></div></>}
      {error && <div className="inline-error" role="alert">{error}</div>}
      <footer><button type="button" className="secondary" disabled={busy} onClick={onClose}>取消</button><button type="submit" className={isForget ? "danger-button" : "primary"} disabled={busy || (isRename && !title.trim())}>{busy ? "处理中…" : isRename ? "保存标题" : isForget ? "忘记记录" : "休眠"}</button></footer>
    </form>
  </Dialog>;
}

const value = (item, camel, snake) => item?.[camel] || item?.[snake] || "";
export const LAST_PROJECT_DIRECTORY_KEY = "codexRemote.lastProjectDirectory";

export function initialProjectDirectory(controller, storage = globalThis.localStorage) {
  try {
    const remembered = storage?.getItem?.(LAST_PROJECT_DIRECTORY_KEY)?.trim();
    if (remembered) return remembered;
  } catch {}
  const state = controller?.getState?.() || {};
  const selectedId = state.selectedCodexId || state.selected_codex_id;
  const selected = (state.codexes || []).find((codex) => value(codex, "codexId", "codex_id") === selectedId);
  return selected?.cwd || state.viewsByCodex?.[selectedId]?.codex?.cwd || state.codexes?.[0]?.cwd || "";
}

export function rememberProjectDirectory(cwd, storage = globalThis.localStorage) {
  const path = String(cwd || "").trim();
  if (!path) return;
  try { storage?.setItem?.(LAST_PROJECT_DIRECTORY_KEY, path); } catch {}
}

export function directoryNotFound(reason) {
  const code = reason?.detail?.code || reason?.code;
  if (code === "ERROR_CODE_DIRECTORY_NOT_FOUND") return true;
  if (/^ERROR_CODE_DIRECTORY_/i.test(code || "")) return false;
  const message = reason?.message || "";
  return /\b(?:ERROR_CODE_)?DIRECTORY_NOT_FOUND\b/i.test(message) || /\bdirectory does not exist:\s*\S/i.test(message);
}

export function parentDirectory(path) {
  const normalized = String(path || "").replace(/\/+$/, "");
  if (!normalized || normalized === "/") return "/";
  const index = normalized.lastIndexOf("/");
  return index <= 0 ? "/" : normalized.slice(0, index);
}

export async function browseDirectory(controller, path) {
  const requested = String(path || "").trim();
  const result = await controller.listDirectories(requested);
  return { path: result?.parentPath || result?.parent_path || requested || "/", directories: result?.directories || [] };
}

export async function performProjectAction(controller, action, { cwd, title = "", sessions = [], createDirectoryIfMissing = false } = {}) {
  if (action === "new") return controller.createCodex({ cwd, title, createDirectoryIfMissing });
  const session = sessions.find((item) => value(item, "sessionId", "session_id") === action);
  if (!session) throw new Error("请选择要打开的项目");
  const managed = value(session, "managedCodexId", "managed_codex_id");
  if (managed) return controller.selectCodex(managed);
  return controller.importSession({ sessionId: action, source: session.source });
}

export async function performRememberedProjectAction(controller, action, options, storage = globalThis.localStorage) {
  const result = await performProjectAction(controller, action, options);
  rememberProjectDirectory(options?.cwd, storage);
  return result;
}

function Breadcrumbs({ path, busy, onNavigate }) {
  const parts = String(path || "").split("/").filter(Boolean);
  return <nav className="directory-breadcrumbs" aria-label="当前目录"><button type="button" disabled={busy} onClick={() => onNavigate("/")}>/</button>{parts.map((part, index) => { const target = `/${parts.slice(0, index + 1).join("/")}`; return <React.Fragment key={target}><span>/</span><button type="button" disabled={busy} onClick={() => onNavigate(target)}>{part}</button></React.Fragment>; })}</nav>;
}

export function OpenProjectDialog({ controller, onClose }) {
  const initialPath = useMemo(() => initialProjectDirectory(controller), [controller]);
  const [stage, setStage] = useState("directory");
  const [cwd, setCwd] = useState(initialPath);
  const [browsePath, setBrowsePath] = useState(initialPath);
  const [directories, setDirectories] = useState([]);
  const [manualPathOpen, setManualPathOpen] = useState(false);
  const [sessions, setSessions] = useState([]);
  const [selected, setSelected] = useState("new");
  const [title, setTitle] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const initialLoadStarted = useRef(false);
  const cleanCwd = cwd.trim();

  const requestClose = () => { if (!busy) onClose(); };
  const loadDirectory = async (path) => {
    if (busy) return;
    setBusy(true); setError("");
    try {
      const result = await browseDirectory(controller, path);
      setBrowsePath(result.path); setCwd(result.path); setDirectories(result.directories);
    } catch (reason) {
      if (directoryNotFound(reason)) setStage("missing");
      else setError(reason?.message || String(reason));
    } finally { setBusy(false); }
  };
  useEffect(() => {
    if (initialLoadStarted.current) return;
    initialLoadStarted.current = true;
    void loadDirectory(initialPath);
  }, []);
  const continueWithDirectory = async (event) => {
    event?.preventDefault();
    if (!cleanCwd || busy) return;
    setBusy(true); setError("");
    try {
      const result = await controller.listSessionCandidates(cleanCwd);
      setCwd(result?.normalizedCwd || result?.normalized_cwd || cleanCwd);
      setSessions(result?.sessions || []); setSelected("new"); setStage("choice");
    } catch (reason) {
      if (directoryNotFound(reason)) setStage("missing");
      else setError(reason?.message || String(reason));
    } finally { setBusy(false); }
  };
  const submitChoice = async (event) => {
    event.preventDefault();
    if (busy) return;
    setBusy(true); setError("");
    try {
      await performRememberedProjectAction(controller, selected, { cwd: cleanCwd, title: title.trim(), sessions });
      onClose();
    } catch (reason) { setError(reason?.message || String(reason)); }
    finally { setBusy(false); }
  };
  const createMissing = async () => {
    if (busy) return;
    setBusy(true); setError("");
    try {
      await performRememberedProjectAction(controller, "new", { cwd: cleanCwd, title: title.trim(), createDirectoryIfMissing: true });
      onClose();
    } catch (reason) { setError(reason?.message || String(reason)); }
    finally { setBusy(false); }
  };
  const candidateRows = useMemo(() => sessions.map((session) => ({ session, id: value(session, "sessionId", "session_id"), managed: value(session, "managedCodexId", "managed_codex_id") })), [sessions]);

  return <Dialog title="打开项目" onClose={requestClose}>
    {stage === "directory" && <form className="dialog-form open-project-form" onSubmit={continueWithDirectory}>
      <p className="dialog-intro">选择工作目录，然后新建 Codex、导入历史 Session，或打开已管理的 Codex。</p>
      <div className="chosen-directory"><span>项目目录</span><code title={browsePath}>{browsePath || "Host 默认目录"}</code></div>
      <section className="directory-browser" aria-label="目录浏览器">
        <div className="directory-browser-head"><button type="button" className="secondary directory-up" disabled={busy || !browsePath || browsePath === "/"} onClick={() => loadDirectory(parentDirectory(browsePath))}>↑ 上级</button><Breadcrumbs path={browsePath} busy={busy} onNavigate={loadDirectory} /><button type="button" className="secondary directory-up" autoFocus disabled={busy} onClick={() => loadDirectory(browsePath)}>刷新</button></div>
        <div className="directory-list">{busy ? <div className="empty-small">正在加载目录…</div> : directories.length ? directories.map((entry) => <button type="button" key={entry.path} onClick={() => loadDirectory(entry.path)}><span>▸</span>{entry.name || entry.path}</button>) : <div className="empty-small">当前目录没有子目录</div>}</div>
        <button type="button" className="secondary choose-directory" disabled={busy || !browsePath} onClick={() => { setCwd(browsePath); setError(""); }}>选择当前目录</button>
      </section>
      <div><button type="button" className="secondary" aria-expanded={manualPathOpen} onClick={() => setManualPathOpen((open) => !open)}>输入路径</button></div>
      <label hidden={!manualPathOpen}>手工输入项目目录<div className="field-with-button"><input autoFocus={manualPathOpen} required={manualPathOpen} value={cwd} onChange={(event) => setCwd(event.target.value)} placeholder="/home/me/sources/project" /><button type="button" className="secondary" disabled={!cleanCwd || busy} onClick={() => loadDirectory(cleanCwd)}>转到</button></div></label>
      {error && <div className="inline-error" role="alert">{error}</div>}
      <footer><button type="button" className="secondary" disabled={busy} onClick={requestClose}>取消</button><button type="submit" className="primary" disabled={!cleanCwd || busy}>{busy ? "检查中…" : "继续"}</button></footer>
    </form>}
    {stage === "choice" && <form className="dialog-form open-project-form" onSubmit={submitChoice}>
      <div className="chosen-directory"><span>项目目录</span><code title={cwd}>{cwd}</code></div>
      <div className="session-candidates project-actions">
        <label className={`candidate ${selected === "new" ? "selected" : ""}`}><input type="radio" name="project-action" checked={selected === "new"} onChange={() => setSelected("new")} /><span><strong>新建空白 Codex</strong><small>在这个目录开始一个新的 Codex session</small></span><em>新建</em></label>
        {candidateRows.map(({ session, id, managed }) => <label className={`candidate ${selected === id ? "selected" : ""}`} key={id}><input type="radio" name="project-action" checked={selected === id} onChange={() => setSelected(id)} /><span><strong>{session.title || "未命名 Session"}</strong><small>{session.preview || session.cwd || id}</small></span><em>{managed ? "打开已有" : "导入历史"}</em></label>)}
        {!candidateRows.length && <div className="empty-small">这个目录没有可导入的历史 Session，仍可新建 Codex。</div>}
      </div>
      {selected === "new" && <label>标题（可选）<input value={title} onChange={(event) => setTitle(event.target.value)} placeholder="默认使用目录名称" /></label>}
      {error && <div className="inline-error" role="alert">{error}</div>}
      <footer><button type="button" className="secondary" disabled={busy} onClick={() => { setStage("directory"); setError(""); }}>返回修改目录</button><button type="submit" className="primary" disabled={busy}>{busy ? "处理中…" : selected === "new" ? "新建并打开" : candidateRows.find((row) => row.id === selected)?.managed ? "打开 Codex" : "导入并打开"}</button></footer>
    </form>}
    {stage === "missing" && <div className="dialog-form missing-directory-confirm">
      <div className="confirm-icon">?</div><div><h3>创建这个目录？</h3><p>目录不存在。确认后将创建目录并新建空白 Codex：</p><code>{cleanCwd}</code></div>
      <label>标题（可选）<input value={title} onChange={(event) => setTitle(event.target.value)} placeholder="默认使用目录名称" /></label>
      {error && <div className="inline-error" role="alert">{error}</div>}
      <footer><button type="button" className="secondary" disabled={busy} onClick={() => { setStage("directory"); setError(""); }}>取消</button><button type="button" className="primary" disabled={busy} onClick={createMissing}>{busy ? "创建中…" : "创建目录并打开"}</button></footer>
    </div>}
  </Dialog>;
}
