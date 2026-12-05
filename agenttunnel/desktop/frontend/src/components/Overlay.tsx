import { useCallback, useEffect, useMemo, useRef, useState, type KeyboardEvent } from "react";
import { Events } from "@wailsio/runtime";
import { Rpc, discover, rediscover } from "../lib/rpc";
import { applyTheme, loadTheme } from "../lib/themes";
import { changesThreadList } from "../lib/threadFold";
import { STATUS_LABEL, threadStatus } from "../lib/threadStatus";
import { lastReply, overlayItems, type OverlayItem, type OverlayProject, type OverlayThread } from "../lib/overlay";
import type { AgentQuestion } from "../lib/questions";
import { QuestionCard } from "./QuestionCard";
import { Markdown } from "./Markdown";

/** The thread.get fields the thread view reads. */
type Detail = {
  id: string;
  messages: { author: string; text: string }[] | null;
  questions: AgentQuestion[] | null;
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
 * app. It is a plain daemon client: type to start a thread or find one, then
 * reply, steer, stop, answer its questions, or open it in the main window.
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
  const [reply, setReply] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const inputRef = useRef<HTMLInputElement>(null);
  const replyRef = useRef<HTMLTextAreaElement>(null);
  const listRef = useRef<HTMLDivElement>(null);
  // The panel is created hidden; the shell's at:overlay-shown flips this.
  const shown = useRef(false);
  const openIdRef = useRef(openId);
  openIdRef.current = openId;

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
      const id = openIdRef.current;
      if (id && touched.has(id)) loadDetail(id).catch(() => undefined);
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
        await rpc.connect();
        if (!live) return;
        // Published only once open: calls on a socket still connecting reject.
        rpcRef.current = rpc;
        setOnline(true);
        await loadList();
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

  const items = useMemo(() => overlayItems(query, projects, threads), [query, projects, threads]);
  const current = Math.min(selected, Math.max(0, items.length - 1));
  const row = openId ? threads.find((t) => t.id === openId) : undefined;
  const status = row ? threadStatus(row) : undefined;
  const running = (row?.runningAgents ?? 0) > 0;
  const pending = useMemo(() => (detail?.questions ?? []).filter((q) => q.status === "pending"), [detail]);
  const latest = useMemo(() => lastReply(detail?.messages), [detail]);

  useEffect(() => {
    listRef.current?.querySelector(`[data-index="${current}"]`)?.scrollIntoView({ block: "nearest" });
  }, [current]);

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

  const openInApp = (id: string) =>
    run(async (rpc) => {
      await rpc.call("app.open", { threadId: id });
      hide(true);
    });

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
    else if (inApp) void openInApp(item.thread.id);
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
      setSelected(Math.min(current + 1, items.length - 1));
    } else if (e.key === "ArrowUp" || (e.ctrlKey && e.key === "p")) {
      e.preventDefault();
      setSelected(Math.max(current - 1, 0));
    } else if (e.key === "Enter" && !e.nativeEvent.isComposing) {
      e.preventDefault();
      activate(items[current], e.metaKey || e.ctrlKey);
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
    } else if (mod && e.key === "o") {
      e.preventDefault();
      void openInApp(openId);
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
    <div className="overlay" data-busy={busy || undefined}>
      {openId ? (
        <section className="overlay-thread" onKeyDown={onThreadKey}>
          <header className="overlay-head">
            <button className="overlay-back" onClick={back} title="Back (Esc)">
              ←
            </button>
            <span className="overlay-title">{row?.title ?? "Thread"}</span>
            {status && STATUS_LABEL[status] && (
              <span className={`status-chip ${status}`}>{STATUS_LABEL[status]}</span>
            )}
          </header>
          <div className="overlay-body">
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
              <p className="overlay-empty">{detail ? (running ? "Working…" : "No reply yet.") : "Loading…"}</p>
            )}
          </div>
          <textarea
            ref={replyRef}
            className="overlay-reply"
            rows={2}
            placeholder={running ? "Steer the running turn…" : "Reply…"}
            value={reply}
            onChange={(e) => setReply(e.target.value)}
            onKeyDown={onReplyKey}
          />
        </section>
      ) : (
        <>
          <input
            ref={inputRef}
            className="overlay-search"
            autoFocus
            spellCheck={false}
            placeholder={online ? "Ask an agent, or find a thread…" : "Connecting to the daemon…"}
            value={query}
            onChange={(e) => {
              setQuery(e.target.value);
              setSelected(0);
            }}
            onKeyDown={onSearchKey}
          />
          <div className="overlay-list" ref={listRef} role="listbox">
            {items.map((item, i) => (
              <div
                key={item.key}
                data-index={i}
                role="option"
                aria-selected={i === current}
                className={`overlay-row${i === current ? " on" : ""}`}
                onMouseMove={() => i !== current && setSelected(i)}
                onClick={(e) => activate(item, e.metaKey || e.ctrlKey)}
              >
                {item.kind === "new" ? (
                  <>
                    <span className="overlay-row-title">
                      New thread: <em>{item.prompt}</em>
                    </span>
                    <span className="overlay-row-meta">{item.project.name}</span>
                  </>
                ) : (
                  <>
                    <span className="overlay-row-title">{item.thread.title}</span>
                    {STATUS_LABEL[item.status] && (
                      <span className={`status-chip ${item.status}`}>{STATUS_LABEL[item.status]}</span>
                    )}
                    {item.project && <span className="overlay-row-meta">{item.project.name}</span>}
                  </>
                )}
              </div>
            ))}
            {online && items.length === 0 && (
              <p className="overlay-empty">
                {projects.length === 0 ? "Add a project in AgentTunnel first." : "No threads yet. Type to start one."}
              </p>
            )}
          </div>
        </>
      )}
      <footer className="overlay-foot">
        {error ? (
          <span className="overlay-error">{error}</span>
        ) : openId ? (
          <span>
            ↵ send · ⇧↵ newline{running ? " · ⌘. stop" : ""} · ⌘O open in app · esc back
          </span>
        ) : (
          <span>↑↓ select · ↵ {items[current]?.kind === "new" ? "start" : "open"} · ⌘↵ open in app · esc close</span>
        )}
      </footer>
    </div>
  );
}
