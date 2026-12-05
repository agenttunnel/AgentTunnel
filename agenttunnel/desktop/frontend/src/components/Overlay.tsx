import { useCallback, useEffect, useMemo, useRef, useState, type KeyboardEvent } from "react";
import { Events } from "@wailsio/runtime";
import { Rpc, discover, rediscover, inDesktopShell, openExternal } from "../lib/rpc";
import { applyTheme, loadTheme } from "../lib/themes";
import { changesThreadList } from "../lib/threadFold";
import { STATUS_LABEL, threadStatus } from "../lib/threadStatus";
import {
  lastReply,
  overlayCounts,
  overlayItems,
  overlayProgress,
  overlaySections,
  type OverlayItem,
  type OverlayProject,
  type OverlayThread,
} from "../lib/overlay";
import { fmtAge } from "../components/ThreadClock";
import type { AgentQuestion } from "../lib/questions";
import { QuestionCard } from "./QuestionCard";
import { Markdown } from "./Markdown";

/** The thread.get fields the thread view and the preview read. */
type Detail = {
  id: string;
  messages: { author: string; text: string; at?: string }[] | null;
  questions: AgentQuestion[] | null;
  tasks?: { name?: string; title?: string; status?: string }[] | null;
  agents?: Record<string, { status?: string; name?: string; role?: string }> | null;
};

/** Coalesces a burst of thread.changed pushes into one refetch. */
const RELOAD_MS = 250;

/** hide asks the shell to dismiss the launcher, optionally bringing the main window forward. */
function hide(focusMain = false) {
  try {
    Promise.resolve(Events.Emit("at:overlay-hide", { focusMain })).catch(() => undefined);
  } catch {
    /* not running under the desktop shell */
  }
}

const errText = (e: unknown) => (e instanceof Error ? e.message : String(e));

/**
 * Overlay is the quick launcher the global shortcut (Option+T) summons over any
 * app. It is a plain daemon client: type to start a thread or find one, browse
 * the live list with a preview beside it, then reply, steer, stop, answer a
 * thread's questions, or open it in the desktop window or the web app.
 *
 * It only fetches while shown: pushes that arrive while it is hidden are
 * dropped, and every summons reloads the list.
 */
export default function Overlay() {
  const rpcRef = useRef<Rpc | null>(null);
  const [online, setOnline] = useState(false);
  const [projects, setProjects] = useState<OverlayProject[]>([]);
  const [threads, setThreads] = useState<OverlayThread[]>([]);
  const [query, setQuery] = useState("");
  const [selected, setSelected] = useState(0);
  const [openId, setOpenId] = useState<string | null>(null);
  const [detail, setDetail] = useState<Detail | null>(null);
  const [previewId, setPreviewId] = useState<string | null>(null);
  const [preview, setPreview] = useState<Detail | null>(null);
  const [reply, setReply] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);
  /** The web app's address, when the daemon serves one. */
  const [webUrl, setWebUrl] = useState("");
  const inputRef = useRef<HTMLInputElement>(null);
  const replyRef = useRef<HTMLTextAreaElement>(null);
  const listRef = useRef<HTMLDivElement>(null);
  // The panel is created hidden; the shell's at:overlay-shown flips this.
  const shown = useRef(false);
  const openIdRef = useRef(openId);
  openIdRef.current = openId;
  const previewIdRef = useRef(previewId);
  previewIdRef.current = previewId;

  const loadList = useCallback(async () => {
    const rpc = rpcRef.current;
    if (!rpc) return;
    const [p, t] = await Promise.all([
      rpc.call<OverlayProject[]>("project.list"),
      rpc.call<OverlayThread[]>("thread.list"),
    ]);
    setProjects(p ?? []);
    setThreads(t ?? []);
  }, []);

  const loadDetail = useCallback(async (id: string) => {
    const rpc = rpcRef.current;
    if (!rpc) return;
    const d = await rpc.call<Detail>("thread.get", { threadId: id });
    if (openIdRef.current === id) setDetail(d);
    if (previewIdRef.current === id) setPreview(d);
  }, []);

  // Connect once; refetch on pushes only while the launcher is on screen.
  useEffect(() => {
    applyTheme(loadTheme());
    let live = true;
    let timer: number | undefined;
    const touched = new Set<string>();
    let listChanged = false;
    const flush = () => {
      timer = undefined;
      if (listChanged) loadList().catch(() => undefined);
      for (const id of touched) {
        if (id === openIdRef.current || id === previewIdRef.current) loadDetail(id).catch(() => undefined);
      }
      listChanged = false;
      touched.clear();
    };
    let rpc: Rpc | null = null;
    discover()
      .then(async (conn) => {
        if (!live) return;
        rpc = new Rpc(conn, rediscover);
        rpc.onStatus((s) => setOnline(s === "online"));
        rpc.onReconnect(() => {
          if (shown.current) loadList().catch(() => undefined);
        });
        rpc.onNotification(({ method, params }) => {
          if (method !== "thread.changed" || !shown.current) return;
          const p = (params ?? {}) as { threadId?: string; type?: string };
          if (changesThreadList(p.type ?? "")) listChanged = true;
          if (p.threadId) touched.add(p.threadId);
          if (timer === undefined) timer = window.setTimeout(flush, RELOAD_MS);
        });
        // The daemon's launcher push: the shell toggles the panel itself, so
        // this window only has to pass the request along.
        rpc.onLauncher(() => forwardLauncherRef.current());
        await rpc.connect();
        if (!live) return;
        // Published only once open: calls on a socket still connecting reject.
        rpcRef.current = rpc;
        setOnline(true);
        await loadList();
        // Where a browser finds the same app; a daemon that hosts no page omits it.
        rpc
          .call<{ webUrl?: string }>("app.info")
          .then((info) => setWebUrl(info?.webUrl ?? ""))
          .catch(() => setWebUrl(""));
      })
      .catch((e) => live && setError(errText(e)));
    return () => {
      live = false;
      window.clearTimeout(timer);
      rpc?.close();
      rpcRef.current = null;
    };
  }, [loadList, loadDetail]);

  // Each summons starts fresh at the search box. Losing focus hides the panel
  // (the shell does it), so blur is when it stops listening.
  useEffect(() => {
    const off = Events.On("at:overlay-shown", () => {
      shown.current = true;
      applyTheme(loadTheme());
      setOpenId(null);
      setDetail(null);
      setPreviewId(null);
      setPreview(null);
      setQuery("");
      setReply("");
      setSelected(0);
      setError(null);
      inputRef.current?.focus();
      if (rpcRef.current) loadList().catch((e) => setError(errText(e)));
    });
    const onBlur = () => {
      shown.current = false;
    };
    window.addEventListener("blur", onBlur);
    return () => {
      if (typeof off === "function") off();
      window.removeEventListener("blur", onBlur);
    };
  }, [loadList]);

  // The daemon owns the shortcut; its push asks this (the launcher window) to
  // show. Forwarding through the shell keeps one toggle path for both the
  // daemon's push and the shell's own fallback binding. Subscribed in the
  // connect effect below, where the Rpc exists.
  const forwardLauncher = () => {
    try {
      Promise.resolve(Events.Emit("at:overlay", null)).catch(() => undefined);
    } catch {
      /* not running under the desktop shell */
    }
  };
  const forwardLauncherRef = useRef(forwardLauncher);
  forwardLauncherRef.current = forwardLauncher;

  const sections = useMemo(() => overlaySections(query, projects, threads), [query, projects, threads]);
  const items = useMemo(() => overlayItems(sections), [sections]);
  /** Key → flat position, so each row renders in O(1). */
  const indexOfKey = useMemo(() => new Map(items.map((item, i) => [item.key, i])), [items]);
  const current = Math.min(selected, Math.max(0, items.length - 1));
  const currentItem = items[current];
  const currentThread = currentItem?.kind === "thread" ? currentItem.thread : undefined;
  const row = openId ? threads.find((t) => t.id === openId) : undefined;
  const running = (row?.runningAgents ?? 0) > 0;
  const pending = useMemo(() => (detail?.questions ?? []).filter((q) => q.status === "pending"), [detail]);
  const latest = useMemo(() => lastReply(detail?.messages), [detail]);
  const tallies = useMemo(
    () => overlayCounts(items.flatMap((i) => (i.kind === "thread" ? [i] : []))),
    [items],
  );
  const progress = useMemo(
    () => overlayProgress(currentThread, preview?.id === currentThread?.id ? preview : null),
    [currentThread, preview],
  );
  const shell = inDesktopShell();

  useEffect(() => {
    listRef.current?.querySelector(`[data-index="${current}"]`)?.scrollIntoView({ block: "nearest" });
  }, [current]);

  // Fetch the highlighted thread's detail for the preview, and drop the old one
  // at once so the pane never shows another thread's numbers.
  useEffect(() => {
    const id = currentThread?.id;
    if (!id) {
      setPreviewId(null);
      setPreview(null);
      return;
    }
    if (id === previewIdRef.current) return;
    setPreviewId(id);
    setPreview(null);
    loadDetail(id).catch(() => undefined);
  }, [currentThread?.id, loadDetail]);

  const run = async (fn: (rpc: Rpc) => Promise<void>) => {
    const rpc = rpcRef.current;
    if (!rpc || busy) return;
    setBusy(true);
    setError(null);
    try {
      await fn(rpc);
    } catch (e) {
      setError(errText(e));
    } finally {
      setBusy(false);
    }
  };

  const openThread = (id: string) => {
    setOpenId(id);
    setDetail(null);
    setReply("");
    setError(null);
    loadDetail(id).catch((e) => setError(errText(e)));
    const t = threads.find((x) => x.id === id);
    if (t?.unseen) rpcRef.current?.call("thread.markSeen", { threadId: id }).catch(() => undefined);
    requestAnimationFrame(() => replyRef.current?.focus());
  };

  const openInApp = (id: string | undefined) =>
    run(async (rpc) => {
      await rpc.call("app.open", id ? { threadId: id } : {});
      hide(true);
    });

  /** openInWeb opens the thread in the browser. The page it loads reads the
   * daemon's own /conn, so it signs in on its own; the launcher only hands the
   * browser a URL. */
  const openInWeb = (id: string | undefined) => {
    if (!webUrl) return;
    openExternal(id ? `${webUrl}/threads/${encodeURIComponent(id)}` : webUrl);
    hide();
  };

  const startThread = (item: Extract<OverlayItem, { kind: "new" }>) =>
    run(async (rpc) => {
      const { threadId } = await rpc.call<{ threadId: string }>("thread.create", { projectId: item.project.id });
      // Detached: the turn belongs to the daemon, not to this launcher.
      await rpc.call("thread.turn.start", { threadId, text: item.prompt, detach: true });
      await loadList();
      openThread(threadId);
    });

  const send = () => {
    const text = reply.trim();
    if (!openId || text === "") return;
    const id = openId;
    return run(async (rpc) => {
      // A running turn takes the message as steering; otherwise it opens a turn.
      if (running) await rpc.call("thread.steer", { threadId: id, text });
      else await rpc.call("thread.turn.start", { threadId: id, text, detach: true });
      setReply("");
      await Promise.all([loadList(), loadDetail(id)]);
    });
  };

  const stop = () => {
    if (!openId || !running) return;
    const id = openId;
    return run(async (rpc) => {
      await rpc.call("thread.turn.stop", { threadId: id });
      await loadList();
    });
  };

  const activate = (item: OverlayItem | undefined, inApp: boolean) => {
    if (!item) return;
    if (item.kind === "new") void startThread(item);
    else if (inApp && shell) void openInApp(item.thread.id);
    else if (inApp && webUrl) openInWeb(item.thread.id);
    else openThread(item.thread.id);
  };

  const back = () => {
    setOpenId(null);
    setDetail(null);
    setError(null);
    requestAnimationFrame(() => inputRef.current?.focus());
  };

  const onSearchKey = (e: KeyboardEvent<HTMLInputElement>) => {
    if (e.key === "ArrowDown" || (e.ctrlKey && e.key === "n")) {
      e.preventDefault();
      setSelected(Math.min(current + 1, Math.max(0, items.length - 1)));
    } else if (e.key === "ArrowUp" || (e.ctrlKey && e.key === "p")) {
      e.preventDefault();
      setSelected(Math.max(current - 1, 0));
    } else if (e.key === "Enter" && !e.nativeEvent.isComposing) {
      e.preventDefault();
      const mod = e.metaKey || e.ctrlKey;
      // Shift+Enter is the browser even though Enter alone opens the thread.
      if (e.shiftKey && mod && webUrl && items[current]?.kind === "thread") {
        openInWeb((items[current] as Extract<OverlayItem, { kind: "thread" }>).thread.id);
        return;
      }
      activate(items[current], mod);
    } else if (e.key === "Escape") {
      e.preventDefault();
      if (query) {
        setQuery("");
        setSelected(0);
      } else hide();
    }
  };

  const onThreadKey = (e: KeyboardEvent<HTMLElement>) => {
    if (!openId) return;
    const mod = e.metaKey || e.ctrlKey;
    if (e.key === "Escape") {
      e.preventDefault();
      back();
    } else if (mod && e.shiftKey && e.key === "o") {
      e.preventDefault();
      openInWeb(openId);
    } else if (mod && e.key === "o") {
      e.preventDefault();
      if (shell) void openInApp(openId);
      else openInWeb(openId);
    } else if (mod && e.key === ".") {
      e.preventDefault();
      void stop();
    }
  };

  const onReplyKey = (e: KeyboardEvent<HTMLTextAreaElement>) => {
    if (e.key === "Enter" && !e.shiftKey && !e.nativeEvent.isComposing) {
      e.preventDefault();
      void send();
    }
  };

  return (
    <div className="ql" data-busy={busy || undefined}>
      {openId ? (
        <section className="ql-thread" onKeyDown={onThreadKey}>
          <header className="ql-head">
            <button className="ql-back" onClick={back} title="Back (Esc)">
              ←
            </button>
            <span className="ql-head-title">
              <span>{row?.title ?? "Thread"}</span>
              <span className="ql-head-sub">
                {[row ? projects.find((p) => p.id === row.projectId)?.name : undefined, row ? STATUS_LABEL[threadStatus(row)] : ""]
                  .filter(Boolean)
                  .join(" · ")}
              </span>
            </span>
            {shell && (
              <button className="sm" onClick={() => void openInApp(openId)} title="Open in the desktop app (⌘O)">
                Open app
              </button>
            )}
            {webUrl && (
              <button className="sm ghost" onClick={() => openInWeb(openId)} title="Open in the browser (⇧⌘O)">
                Web
              </button>
            )}
          </header>
          <div className="ql-body-thread">
            {pending.map((q) => (
              <QuestionCard
                key={q.questionId}
                question={q}
                askedBy={q.agentId}
                onAnswer={async (selected, text) => {
                  await rpcRef.current?.call("question.answer", {
                    threadId: openId,
                    questionId: q.questionId,
                    selected,
                    text,
                  });
                  await loadDetail(openId);
                }}
                onDismiss={async () => {
                  await rpcRef.current?.call("question.dismiss", { threadId: openId, questionId: q.questionId });
                  await loadDetail(openId);
                }}
                onSettled={() => replyRef.current?.focus()}
              />
            ))}
            {latest ? (
              <Markdown text={latest} />
            ) : (
              <p className="ql-empty">{detail ? (running ? "Working…" : "No reply yet.") : "Loading…"}</p>
            )}
          </div>
          <div className="ql-reply">
            <textarea
              ref={replyRef}
              rows={2}
              placeholder={running ? "Steer the running turn…" : "Reply…"}
              value={reply}
              onChange={(e) => setReply(e.target.value)}
              onKeyDown={onReplyKey}
            />
            <button className="primary ql-send" onClick={() => void send()} disabled={busy || reply.trim() === ""}>
              {running ? "Steer" : "Send"}
            </button>
          </div>
        </section>
      ) : (
        <>
          <div className="ql-search">
            <span className="ql-search-icon" aria-hidden="true">
              ⌕
            </span>
            <input
              ref={inputRef}
              autoFocus
              spellCheck={false}
              placeholder={online ? "Ask an agent, or find a thread…" : "Connecting to the daemon…"}
              value={query}
              onChange={(e) => {
                setQuery(e.target.value);
                setSelected(0);
              }}
              onKeyDown={onSearchKey}
              aria-label="Ask an agent or find a thread"
            />
            <div className="ql-tally">
              {tallies.asking > 0 && <span className="status-chip asking">{tallies.asking} need you</span>}
              {tallies.running > 0 && <span className="status-chip running">{tallies.running} working</span>}
              {tallies.unseen > 0 && <span className="status-chip unseen">{tallies.unseen} done</span>}
            </div>
          </div>

          <div className={`ql-body${currentThread ? "" : " solo"}`}>
            <div className="ql-list" ref={listRef} role="listbox" aria-label="Threads and new prompts">
              {sections.map((section) => (
                <div key={section.key}>
                  {section.title && <div className="ql-section">{section.title}</div>}
                  {section.items.map((item) => {
                    const index = indexOfKey.get(item.key) ?? 0;
                    return (
                      <LauncherRow
                        key={item.key}
                        item={item}
                        index={index}
                        active={index === current}
                        onHover={() => index !== current && setSelected(index)}
                        onClick={(e) => activate(item, e.metaKey || e.ctrlKey)}
                      />
                    );
                  })}
                </div>
              ))}
              {online && items.length === 0 && (
                <p className="ql-empty">
                  {projects.length === 0
                    ? "Add a project in AgentTunnel first."
                    : query.trim()
                      ? "No matching threads. Press Enter to start one."
                      : "No threads yet. Type to start one."}
                </p>
              )}
            </div>
            {currentThread && (
              <aside className="ql-preview" aria-label="Thread preview">
                <PreviewPane
                  row={currentThread}
                  detail={preview?.id === currentThread.id ? preview : null}
                  progress={progress}
                />
              </aside>
            )}
          </div>
        </>
      )}
      <footer className="ql-foot">
        {error ? (
          <span className="ql-error">{error}</span>
        ) : openId ? (
          <span className="ql-keys">
            <span>
              <kbd className="ql-kbd">↵</kbd> send
            </span>
            <span>
              <kbd className="ql-kbd">⇧↵</kbd> newline
            </span>
            {running && (
              <span>
                <kbd className="ql-kbd">⌘.</kbd> stop
              </span>
            )}
            {shell && (
              <span>
                <kbd className="ql-kbd">⌘O</kbd> app
              </span>
            )}
            {webUrl && (
              <span>
                <kbd className="ql-kbd">⇧⌘O</kbd> web
              </span>
            )}
            <span>
              <kbd className="ql-kbd">esc</kbd> back
            </span>
          </span>
        ) : (
          <span className="ql-keys">
            <span>
              <kbd className="ql-kbd">↑↓</kbd> select
            </span>
            <span>
              <kbd className="ql-kbd">↵</kbd> {currentItem?.kind === "new" ? "start" : "open"}
            </span>
            {shell && (
              <span>
                <kbd className="ql-kbd">⌘↵</kbd> app
              </span>
            )}
            {webUrl && (
              <span>
                <kbd className="ql-kbd">⇧⌘↵</kbd> web
              </span>
            )}
            <span>
              <kbd className="ql-kbd">esc</kbd> close
            </span>
          </span>
        )}
      </footer>
    </div>
  );
}

/** LauncherRow is one line in the list: a thread, or a prompt to start one. */
function LauncherRow({
  item,
  index,
  active,
  onHover,
  onClick,
}: {
  item: OverlayItem;
  index: number;
  active: boolean;
  onHover: () => void;
  onClick: (e: { metaKey: boolean; ctrlKey: boolean }) => void;
}) {
  if (item.kind === "new") {
    return (
      <div
        data-index={index}
        role="option"
        aria-selected={active}
        className={`ql-row new${active ? " on" : ""}`}
        onMouseMove={onHover}
        onClick={onClick}
      >
        <span className="ql-row-main">
          <span className="ql-row-title">
            Start <em>“{item.prompt}”</em>
          </span>
          <span className="ql-row-sub">{item.project.name}</span>
        </span>
        <span className="ql-new-label">↵ start</span>
      </div>
    );
  }
  const t = item.thread;
  const status = STATUS_LABEL[item.status];
  const running = (t.runningAgents ?? 0) > 0;
  return (
    <div
      data-index={index}
      role="option"
      aria-selected={active}
      className={`ql-row${active ? " on" : ""}`}
      onMouseMove={onHover}
      onClick={onClick}
    >
      <span className="ql-row-main">
        <span className="ql-row-title">{t.title}</span>
        <span className="ql-row-sub">{threadSubtitle(t, item.project?.name)}</span>
      </span>
      <span className="ql-row-side">
        {running && (
          <span className="ql-mark run" title={`${t.runningAgents} agent(s) running`}>
            <i className="ql-dot spin" />
            {t.runningAgents}
          </span>
        )}
        {status && <span className={`status-chip ${item.status}`}>{status}</span>}
        <span className="ql-row-meta">{item.project?.name ?? ""}</span>
      </span>
    </div>
  );
}

/** threadSubtitle is the quiet second line: activity age plus the shape of the
 * work (agents, draft, subthread, schedule). */
function threadSubtitle(t: OverlayThread, projectName?: string): string {
  const bits: string[] = [];
  const age = fmtAge(t.updatedAt);
  if (age) bits.push(age === "now" ? "active now" : `active ${age} ago`);
  if (t.draft) bits.push("draft");
  if (t.parentThreadId) bits.push("subthread");
  if (t.waiting) bits.push("scheduled");
  if ((t.agents ?? 0) > 1) bits.push(`${t.agents} agents`);
  if (bits.length === 0) bits.push(projectName ?? "thread");
  return bits.join(" · ");
}

/** PreviewPane is the right-hand glance at the highlighted thread: status,
 * progress, the plan, the team, and the newest reply. */
function PreviewPane({
  row,
  detail,
  progress,
}: {
  row: OverlayThread;
  detail: Detail | null;
  progress: ReturnType<typeof overlayProgress>;
}) {
  const reply = detail ? lastReply(detail.messages) : undefined;
  const loaded = detail?.id === row.id;
  const agents = loaded ? Object.entries(detail?.agents ?? {}) : [];
  const planPct = progress.tasksTotal > 0 ? Math.round((progress.tasksDone / progress.tasksTotal) * 100) : 0;
  return (
    <>
      <div className="ql-pv-head">
        <span className="ql-pv-title">{row.title}</span>
        <span className={`status-chip ${threadStatus(row)}`}>{STATUS_LABEL[threadStatus(row)]}</span>
      </div>
      <div className="ql-pv-meta">
        {row.worktree?.branch && (
          <span>
            branch <b>{row.worktree.branch}</b>
          </span>
        )}
        <span>
          <b>{row.messages}</b> messages
        </span>
        {row.updatedAt && <span>updated {fmtAge(row.updatedAt)}</span>}
      </div>

      <div className="ql-pv-stats">
        <div className="ql-stat">
          <div className="ql-stat-k">Agents</div>
          <div className={`ql-stat-v${progress.agentsRunning > 0 ? " run" : ""}`}>
            {progress.agentsTotal === 0 ? "—" : `${progress.agentsRunning}/${progress.agentsTotal}`}
          </div>
        </div>
        <div className="ql-stat">
          <div className="ql-stat-k">Done</div>
          <div className={`ql-stat-v${progress.agentsDone > 0 ? " ok" : ""}`}>{progress.agentsDone}</div>
        </div>
        {progress.agentsFailed > 0 && (
          <div className="ql-stat">
            <div className="ql-stat-k">Failed</div>
            <div className="ql-stat-v err">{progress.agentsFailed}</div>
          </div>
        )}
        <div className="ql-stat">
          <div className="ql-stat-k">Messages</div>
          <div className="ql-stat-v">{row.messages}</div>
        </div>
      </div>

      {progress.tasksTotal > 0 && (
        <div>
          <div className="ql-pv-label">
            Plan · {progress.tasksDone}/{progress.tasksTotal} done
          </div>
          <div className="ql-bar" role="progressbar" aria-valuenow={planPct} aria-valuemin={0} aria-valuemax={100}>
            <i style={{ width: `${planPct}%` }} />
          </div>
        </div>
      )}

      {agents.length > 0 && (
        <div>
          <div className="ql-pv-label">Team</div>
          <ul className="ql-team">
            {agents.slice(0, 6).map(([id, a]) => (
              <li key={id}>
                <i className={`ql-dot${a.status === "running" ? " spin" : ""}`} style={dotStyle(a.status)} />
                <span className="ql-team-name">{a.name || a.role || id}</span>
                <span className="ql-team-status">{a.status}</span>
              </li>
            ))}
          </ul>
        </div>
      )}

      <div className="ql-pv-reply-wrap">
        <div className="ql-pv-label">Latest reply</div>
        <div className="ql-pv-reply">
          {!loaded ? (
            <p className="ql-empty">Loading…</p>
          ) : reply ? (
            <Markdown text={reply} />
          ) : (
            <p className="ql-empty">{row.runningAgents ? "Working…" : "No reply yet."}</p>
          )}
        </div>
      </div>
    </>
  );
}

/** dotStyle colours the roster dot by agent status; a running agent keeps the
 * spinner's transparent centre. */
function dotStyle(status?: string): { background: string } {
  switch (status) {
    case "running":
      return { background: "transparent" };
    case "succeeded":
      return { background: "var(--ok)" };
    case "failed":
    case "cancelled":
      return { background: "var(--err)" };
    default:
      return { background: "var(--faint)" };
  }
}
