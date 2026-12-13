// The status island: two windows over one page. The pill (`?island=1`) hugs
// the MacBook camera housing and folds the thread list into one badge; the
// drop-down (`?island=1&list=1`) is the list panel the pill opens, where a
// question is answered in place and anything else opens in the main window.
//
// Like the overlay, each webview is its own daemon client with its own feed —
// there is no shared thread store. The pill page's feed is always on (the pill
// is always on screen); the list page only listens while shown. PR decisions
// never push, so both also poll thread.list's approvals leg on a slow timer.

import { useCallback, useEffect, useRef, useState, type KeyboardEvent } from "react";
import { Events } from "@wailsio/runtime";
import { Rpc, discover, rediscover } from "../lib/rpc";
import { applyRemotePrefs } from "../lib/prefs";
import { loadTheme, paintTheme, onRemoteTheme } from "../lib/themes";
import { changesThreadList } from "../lib/threadFold";
import { approvalWaiting, islandRows, islandState, type IslandThread } from "../lib/island";
import { STATUS_LABEL, threadStatus } from "../lib/threadStatus";
import { QuestionCard } from "./QuestionCard";
import type { AgentQuestion } from "../lib/questions";

/** Coalesces a burst of thread.changed pushes into one refetch. */
const RELOAD_MS = 250;

/** PR state lives behind the forge cache's TTL, not the event log, so the
 * island asks for the approvals leg on its own slow cadence. */
const ISLAND_POLL_MS = 20_000;

/** emitIsland sends one pointer or key tell to the shell. */
function emitIsland(name: string) {
  try {
    Promise.resolve(Events.Emit(name, null)).catch(() => undefined);
  } catch {
    /* not running under the desktop shell */
  }
}

/** hide asks the shell to dismiss the island's list panel. */
function hide() {
  emitHide(false);
}

/** emitHide dismisses the panel; focusMain brings the main window forward,
 * carrying the thread so the shell can hand it to a recreated window. */
function emitHide(focusMain: boolean, threadId?: string) {
  try {
    Promise.resolve(
      Events.Emit("at:island-hide", { focusMain, ...(threadId ? { threadId } : {}) }),
    ).catch(() => undefined);
  } catch {
    /* not running under the desktop shell */
  }
}

export default function Island() {
  const list = new URLSearchParams(window.location.search).has("list");
  return list ? <IslandList /> : <IslandPill />;
}

/** The pill view: the fold, one badge, one click to drop the list down. */
function IslandPill() {
  const [online, setOnline] = useState(false);
  const [threads, setThreads] = useState<IslandThread[]>([]);
  const rpcRef = useRef<Rpc | null>(null);

  const load = useCallback(async () => {
    const rpc = rpcRef.current;
    if (!rpc) return;
    const t = await rpc.call<IslandThread[]>("thread.list", { approvals: true });
    setThreads(t ?? []);
  }, []);

  // The pill is always on screen, so its feed and poll are always on.
  useEffect(() => {
    paintTheme(loadTheme());
    let live = true;
    let timer: number | undefined;
    const flush = () => {
      timer = undefined;
      load().catch(() => undefined);
    };
    let rpc: Rpc | null = null;
    discover()
      .then(async (conn) => {
        if (!live) return;
        rpc = new Rpc(conn, rediscover);
        rpc.onStatus((s) => setOnline(s === "online"));
        rpc.onReconnect(() => load().catch(() => undefined));
        rpc.onAppOpen(({ threadId }) => {
          // While the main window is away under keep-running, this page is
          // the forward target the launch lock points at: `agenttunnel <dir>`
          // arrives here as an app.open push, and only the shell can answer
          // it by raising (or recreating) the main window.
          void openMain(threadId);
        });
        rpc.onNotification(({ method, params }) => {
          if (method === "prefs.changed") {
            applyRemotePrefs(params as Record<string, string | null>);
            return;
          }
          if (method !== "thread.changed") return;
          const p = (params ?? {}) as { type?: string };
          if (changesThreadList(p.type ?? "") && timer === undefined) {
            timer = window.setTimeout(flush, RELOAD_MS);
          }
        });
        await rpc.connect();
        if (!live) return;
        rpcRef.current = rpc;
        setOnline(true);
        await load();
      })
      .catch(() => {
        /* discover retries behind the scenes; the pill shows offline */
      });
    const poll = window.setInterval(() => load().catch(() => undefined), ISLAND_POLL_MS);
    return () => {
      live = false;
      window.clearTimeout(timer);
      window.clearInterval(poll);
      rpc?.close();
      rpcRef.current = null;
    };
  }, [load]);

  // Another window saved a theme: repaint to match.
  useEffect(() => onRemoteTheme(paintTheme), []);

  // An island thread was opened elsewhere in the app (the list's hide
  // nudge): recount without waiting out the poll.
  useEffect(() => {
    const off = Events.On("at:island-changed", () => load().catch(() => undefined));
    return () => {
      if (typeof off === "function") off();
    };
  }, [load]);

  const state = islandState(threads);
  const open = () => {
    try {
      Promise.resolve(Events.Emit("at:island-toggle", null)).catch(() => undefined);
    } catch {
      /* not running under the desktop shell */
    }
  };
  // The press half of a click, reported at mouse-DOWN: its own key-steal
  // hides the list before the click event runs, and the shell needs to know
  // the list stood open where the pointer went down (see at:island-press).
  const press = () => {
    try {
      Promise.resolve(Events.Emit("at:island-press", null)).catch(() => undefined);
    } catch {
      /* not running under the desktop shell */
    }
  };
  // The pill's hover action: resting on the pill drops the list down; the
  // shell closes it again once the pointer has left the pill and the list.
  const hover = () => emitIsland("at:island-hover");
  const leave = () => emitIsland("at:island-leave");
  /** Raises (or recreates) the main window on a forwarded open. */
  const openMain = (threadId?: string) => {
    try {
      Promise.resolve(
        Events.Emit("at:island-open-main", { threadId: threadId ?? "" }),
      ).catch(() => undefined);
    } catch {
      /* not running under the desktop shell */
    }
  };

  const count = state.phase === "needsyou" ? state.needsYou : state.working;
  const label =
    state.phase === "needsyou" ? "Needs you" : state.phase === "working" ? "Working" : online ? "AgentTunnel" : "Offline";

  // The camera housing masks the centre of the notch window (a notched
  // display's cutout is ~200pt wide), so the two wings sit on either side of
  // a reserved middle strip: dot and count to its left, the label to its
  // right. On a display without a notch the strip is just empty shape.
  return (
    <button
      type="button"
      className={`island-pill ${state.phase}${online ? "" : " offline"}`}
      onClick={open}
      onMouseDown={press}
      onMouseEnter={hover}
      onMouseLeave={leave}
      aria-label={`Thread status: ${label.toLowerCase()}`}
    >
      <span className="island-wing left">
        <span className={`island-dot ${state.phase === "needsyou" ? "warn" : state.phase === "working" ? "run" : ""}`} />
        {count > 1 && <span className="island-count">{count}</span>}
      </span>
      <span className="island-notch" aria-hidden="true" />
      <span className="island-wing right">
        <span className="island-label">{label}</span>
      </span>
    </button>
  );
}

/** The thread.get fields the list's expanded rows read. */
type Detail = { id: string; questions: AgentQuestion[] | null };

/** The list view: what wants the user, most urgent first, answered in place. */
function IslandList() {
  const [online, setOnline] = useState(false);
  const [threads, setThreads] = useState<IslandThread[]>([]);
  const [openId, setOpenId] = useState<string | null>(null);
  const [detail, setDetail] = useState<Detail | null>(null);
  const [error, setError] = useState<string | null>(null);
  /** The highlighted row the arrows move and Enter opens. */
  const [cursor, setCursor] = useState(0);
  const rpcRef = useRef<Rpc | null>(null);
  // The panel is created hidden; the shell's at:island-shown flips this.
  const shown = useRef(false);
  const openIdRef = useRef<string | null>(null);
  openIdRef.current = openId;
  // The panel takes focus when the shell shows it (and only then): typing in
  // a question card must survive every refetch.
  const panelRef = useRef<HTMLDivElement>(null);

  const load = useCallback(async () => {
    const rpc = rpcRef.current;
    if (!rpc) return;
    const t = await rpc.call<IslandThread[]>("thread.list", { approvals: true });
    setThreads(t ?? []);
  }, []);

  const loadDetail = useCallback(async (id: string) => {
    const rpc = rpcRef.current;
    if (!rpc) return;
    setDetail(await rpc.call<Detail>("thread.get", { threadId: id }));
  }, []);

  const refresh = useCallback(
    (id: string | null) => {
      load().catch(() => undefined);
      if (id) loadDetail(id).catch(() => undefined);
    },
    [load, loadDetail],
  );

  // Connect once; refetch on pushes only while the panel is on screen.
  useEffect(() => {
    paintTheme(loadTheme());
    let live = true;
    let timer: number | undefined;
    let poll: number | undefined;
    const flush = () => {
      timer = undefined;
      if (shown.current) refresh(openIdRef.current);
    };
    let rpc: Rpc | null = null;
    discover()
      .then(async (conn) => {
        if (!live) return;
        rpc = new Rpc(conn, rediscover);
        rpc.onStatus((s) => setOnline(s === "online"));
        rpc.onReconnect(() => {
          if (shown.current) refresh(openIdRef.current);
        });
        rpc.onNotification(({ method, params }) => {
          if (method === "prefs.changed") {
            applyRemotePrefs(params as Record<string, string | null>);
            return;
          }
          if (method !== "thread.changed" || !shown.current) return;
          const p = (params ?? {}) as { type?: string };
          if (changesThreadList(p.type ?? "") && timer === undefined) {
            timer = window.setTimeout(flush, RELOAD_MS);
          }
        });
        await rpc.connect();
        if (!live) return;
        rpcRef.current = rpc;
        setOnline(true);
        await load();
      })
      .catch((e) => live && setError(e instanceof Error ? e.message : String(e)));
    poll = window.setInterval(() => {
      if (shown.current) load().catch(() => undefined);
    }, ISLAND_POLL_MS);
    const onShown = () => {
      shown.current = true;
      paintTheme(loadTheme());
      setOpenId(null);
      setDetail(null);
      setCursor(0);
      refresh(openIdRef.current);
      panelRef.current?.focus();
    };
    const off = Events.On("at:island-shown", onShown);
    const onBlur = () => {
      shown.current = false;
    };
    window.addEventListener("blur", onBlur);
    return () => {
      live = false;
      window.clearTimeout(timer);
      window.clearInterval(poll);
      if (typeof off === "function") off();
      window.removeEventListener("blur", onBlur);
      rpc?.close();
      rpcRef.current = null;
    };
  }, [load, refresh]);

  useEffect(() => onRemoteTheme(paintTheme), []);

  /** Opens a thread in the main window and dismisses the panel. */
  const openInApp = async (id: string) => {
    const rpc = rpcRef.current;
    if (!rpc) return;
    try {
      // Opening the thread from the island is itself the acknowledgement of
      // its waiting decisions: app.open for a thread the main window already
      // shows changes nothing there, so markSeen comes from here.
      await rpc.call("thread.markSeen", { threadId: id });
      await rpc.call("app.open", { threadId: id });
      // app.open tells the daemon; bringing the window forward is the shell's
      // half, and the main page may be suspended when hidden — or destroyed,
      // under keep-running, in which case the shell recreates it and hands
      // the thread to the fresh page itself.
      emitHide(true, id);
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e));
    }
  };

  const activate = (t: IslandThread) => {
    setError(null);
    if ((t.pendingQuestions ?? 0) > 0) {
      // A question is answered here, without leaving the island.
      setOpenId(openId === t.id ? null : t.id);
      if (openId !== t.id) {
        setDetail(null);
        loadDetail(t.id).catch((e) => setError(e instanceof Error ? e.message : String(e)));
      }
      return;
    }
    void openInApp(t.id);
  };

  // The rows list replaces wholesale on every refetch, so clamp the cursor
  // instead of tracking rows by key: the list is short and urgency-ordered.
  const rows = islandRows(threads);
  const state = islandState(threads);
  const current = Math.min(cursor, Math.max(0, rows.length - 1));

  const onKey = (e: KeyboardEvent<HTMLDivElement>) => {
    // Typing inside a question card is the card's business: its keys must not
    // move the highlight or open a thread. Its Escape never reaches here
    // either — the card swallows it so the answer being typed survives, and
    // the chain below only starts once no card holds the keys.
    const inCard = e.target instanceof HTMLElement && e.target.closest(".question-card") != null;
    if (inCard) return;
    if (e.key === "ArrowDown" || e.key === "ArrowUp") {
      e.preventDefault();
      setCursor(Math.min(Math.max(current + (e.key === "ArrowDown" ? 1 : -1), 0), Math.max(0, rows.length - 1)));
    } else if (e.key === "Enter") {
      e.preventDefault();
      const t = rows[current];
      if (t) activate(t);
    } else if (e.key === "Escape") {
      e.preventDefault();
      if (openId) {
        setOpenId(null);
        setDetail(null);
        panelRef.current?.focus();
      } else hide();
    }
  };

  return (
    <div
      className="island-list"
      tabIndex={-1}
      onKeyDown={onKey}
      onMouseEnter={() => emitIsland("at:island-list-enter")}
      onMouseLeave={() => emitIsland("at:island-list-leave")}
      ref={panelRef}
    >
      <header className="island-head">
        <span className="island-head-title">Needs you</span>
        <span className="island-head-sub">
          {state.needsYou} waiting · {state.working} working
        </span>
      </header>
      <div className="island-body">
        {rows.map((t, i) => {
          const status = threadStatus(t);
          const expanded = openId === t.id;
          const pending = expanded && detail?.id === t.id ? (detail.questions ?? []).filter((q) => q.status === "pending") : [];
          return (
            <div key={t.id} className={`island-row${expanded ? " open" : ""}`}>
              <button
                type="button"
                className={`island-row-main${i === current ? " on" : ""}`}
                onMouseEnter={() => i !== current && setCursor(i)}
                onClick={() => activate(t)}
              >
                <span className="island-row-title">{t.title}</span>
                <span className="island-row-sub">{rowReason(t)}</span>
                {(t.runningAgents ?? 0) > 0 && <span className="island-row-run">{t.runningAgents}</span>}
                {STATUS_LABEL[status] && <span className={`status-chip ${status}`}>{STATUS_LABEL[status]}</span>}
              </button>
              {expanded &&
                (pending.length > 0 ? (
                  pending.map((q) => (
                    <QuestionCard
                      key={q.questionId}
                      question={q}
                      askedBy={q.agentId}
                      onAnswer={async (selected, text) => {
                        await rpcRef.current?.call("question.answer", {
                          threadId: t.id,
                          questionId: q.questionId,
                          selected,
                          text,
                        });
                        refresh(t.id);
                      }}
                      onDismiss={async () => {
                        await rpcRef.current?.call("question.dismiss", { threadId: t.id, questionId: q.questionId });
                        refresh(t.id);
                      }}
                    />
                  ))
                ) : detail?.id === t.id ? (
                  <p className="island-empty">Nothing left to answer — it was handled elsewhere.</p>
                ) : (
                  <p className="island-empty">Loading…</p>
                ))}
            </div>
          );
        })}
        {online && rows.length === 0 && (
          <p className="island-empty">Nothing waits on you. Agents are quiet or still working.</p>
        )}
        {error && <p className="island-error">{error}</p>}
      </div>
      <footer className="island-foot">
        <span>
          <kbd>esc</kbd> close · <kbd>↑↓</kbd> move · <kbd>↵</kbd> open · click a question to answer it here
        </span>
      </footer>
    </div>
  );
}

/** rowReason says why a row wants the user, derived from the folded count. */
function rowReason(t: IslandThread): string {
  const bits: string[] = [];
  if ((t.pendingQuestions ?? 0) > 0) bits.push(`${t.pendingQuestions} question${(t.pendingQuestions ?? 0) > 1 ? "s" : ""}`);
  if (t.reviewUrl && t.unseen) bits.push("unread review verdict");
  if (approvalWaiting(t)) bits.push("PR review decision");
  if (bits.length === 0 && t.unseen) bits.push("finished turn");
  if (bits.length === 0 && (t.runningAgents ?? 0) > 0) bits.push("working");
  return bits.join(" · ");
}
