import { useCallback, useEffect, useMemo, useRef, useState, useSyncExternalStore } from "react";
import type { ThreadState, ThreadSummary, Project } from "../App";
import type { Rpc } from "../lib/rpc";
import type { LogChunk } from "../lib/liveLog";
import { parseThreadEvent } from "../lib/threadFold";
import type { ToolCall } from "../lib/toolCalls";
import { GENERAL_ID, GENERAL_PROJECT, placeOf } from "../lib/threads";
import {
  askerName,
  createRunStore,
  detailKey,
  runningTurn,
  type RunStore,
} from "../lib/missionControl";
import { groupSuperThreads } from "./SuperView";
import { QuestionCard } from "./QuestionCard";
import { Elapsed, KIND_LABEL } from "./TurnActivity";

type Details = Record<string, ThreadState>;

type Props = {
  rpc: Rpc | null;
  /** Bumped after a dropped socket comes back: the screen reads its threads again. */
  resync: number;
  threads: ThreadSummary[];
  projects: Project[];
  /** Role id → display name, for a question's asker. */
  roleNames: Record<string, string>;
  openProjectIds: string[];
  onOpenProject: (id: string) => void;
  onAddProject: () => void;
  onRemoveProject: (id: string) => Promise<void>;
  onOpenThread: (t: ThreadSummary) => void;
  /** Re-reads the thread list (App's reloadBoardThreads). */
  onReadList: () => Promise<void>;
};

const titleOf = (t: ThreadSummary) => t.title || "Untitled thread";

/** A map with the keys not in `keep` removed; the same map when nothing is. */
function keepKeys<T>(prev: Record<string, T>, keep: ReadonlySet<string>): Record<string, T> {
  const drop = Object.keys(prev).filter((id) => !keep.has(id));
  if (drop.length === 0) return prev;
  const next = { ...prev };
  for (const id of drop) delete next[id];
  return next;
}

/**
 * MissionControl is the home screen across every project: threads that need an
 * answer (answered inline), running ones with their lead's status, finished
 * ones not yet looked at, and the quiet rest. The thread list comes from App
 * (kept fresh by thread.changed); this screen re-reads a thread only when its
 * summary row changes, and follows the running threads' output over the
 * subscription they already have.
 */
export function MissionControl({
  rpc,
  resync,
  threads,
  projects,
  roleNames,
  openProjectIds,
  onOpenProject,
  onAddProject,
  onRemoveProject,
  onOpenThread,
  onReadList,
}: Props) {
  const groups = useMemo(() => groupSuperThreads(threads), [threads]);
  const names = useMemo(
    () => new Map<string, string>([[GENERAL_ID, GENERAL_PROJECT.name], ...projects.map((p): [string, string] => [p.id, p.name])]),
    [projects],
  );
  const projectOf = (t: ThreadSummary) => {
    const place = placeOf(t);
    return place ? names.get(place) : undefined;
  };
  const [store] = useState<RunStore>(createRunStore);
  const [details, setDetails] = useState<Details>({});
  const [detailErrors, setDetailErrors] = useState<Record<string, string>>({});
  const [quietOpen, setQuietOpen] = useState(false);

  // Threads whose details the screen reads: those asking, and those running.
  const watched = [...groups.attention, ...groups.running];
  const watchKey = watched.map((t) => `${t.id}\u001f${detailKey(t)}`).join("\u001e");
  const runningIds = groups.running.map((t) => t.id);
  const runningKey = runningIds.join("\u001f");

  // The newest read issued per thread: an older reply that lands later is stale.
  const reads = useRef(new Map<string, number>());
  // The summary key each thread was last read at, so an unchanged row is not read again.
  const readKeys = useRef(new Map<string, string>());
  const detailsResync = useRef(resync);
  const rowsResync = useRef(resync);

  const readThread = useCallback(
    async (id: string): Promise<void> => {
      if (!rpc) return;
      const seq = (reads.current.get(id) ?? 0) + 1;
      reads.current.set(id, seq);
      try {
        const state = await rpc.call<ThreadState>("thread.get", { threadId: id });
        if (reads.current.get(id) !== seq) return;
        store.setTurn(id, runningTurn(state));
        setDetails((prev) => ({ ...prev, [id]: state }));
        setDetailErrors((prev) => {
          if (!(id in prev)) return prev;
          const next = { ...prev };
          delete next[id];
          return next;
        });
      } catch (e) {
        if (reads.current.get(id) !== seq) return;
        setDetailErrors((prev) => ({ ...prev, [id]: e instanceof Error ? e.message : String(e) }));
      }
    },
    [rpc, store],
  );

  // Read the details of each watched thread whose summary row changed. A
  // reconnect reads them all again. Threads that no longer show are dropped.
  useEffect(() => {
    if (!rpc) return;
    if (detailsResync.current !== resync) {
      detailsResync.current = resync;
      readKeys.current.clear();
    }
    const live = new Set(watched.map((t) => t.id));
    for (const id of [...reads.current.keys()]) {
      if (live.has(id)) continue;
      reads.current.delete(id);
      readKeys.current.delete(id);
    }
    setDetails((prev) => keepKeys(prev, live));
    setDetailErrors((prev) => keepKeys(prev, live));
    for (const t of watched) {
      const key = detailKey(t);
      if (readKeys.current.get(t.id) === key) continue;
      readKeys.current.set(t.id, key);
      void readThread(t.id);
    }
    // `watched` is derived from watchKey, so the effect reruns exactly when it changes.
  }, [rpc, resync, watchKey, readThread]);

  // A running thread's lines: its persisted log, then the output that follows.
  // The subscribe comes first, so output sent while the log loads is held and
  // merged after it. Rows for threads that stopped running are closed.
  useEffect(() => {
    if (!rpc) return;
    if (rowsResync.current !== resync) {
      rowsResync.current = resync;
      store.closeAll();
    }
    store.retain(new Set(runningIds));
    for (const id of runningIds) {
      if (store.isOpen(id)) continue;
      const token = store.open(id);
      rpc.call("thread.subscribe", { threadId: id }).catch(() => undefined);
      rpc
        .call<LogChunk[] | null>("thread.logs", { threadId: id })
        .then(
          (entries) => store.snapshot(id, token, entries ?? []),
          () => store.snapshot(id, token, []),
        );
    }
    // runningIds is derived from runningKey, so the effect reruns exactly when it changes.
  }, [rpc, store, resync, runningKey]);

  // Agent output for the running rows. Frames for other threads are dropped by the store.
  useEffect(() => {
    if (!rpc) return;
    return rpc.onThreadEvent((raw) => {
      const ev = parseThreadEvent(raw);
      if (!ev || ev.type !== "agent.output") return;
      store.frame(ev.threadId, {
        agentId: String(ev.payload.agentId ?? ""),
        kind: String(ev.payload.kind ?? "text"),
        text: String(ev.payload.text ?? ""),
        at: ev.at,
        tool: ev.payload.tool as ToolCall | undefined,
      });
    });
  }, [rpc, store]);

  /** Answers a question, then reads its thread and the list again. A failed
   * answer rejects to the card, which shows the error beside its buttons. */
  const settle = (threadId: string) => Promise.all([readThread(threadId), onReadList()]).then(() => undefined);
  const answer = async (threadId: string, questionId: string, selected: string[], text: string) => {
    if (!rpc) throw new Error("Not connected to the daemon.");
    await rpc.call("question.answer", { threadId, questionId, selected, text });
    await settle(threadId);
  };
  const dismiss = async (threadId: string, questionId: string) => {
    if (!rpc) throw new Error("Not connected to the daemon.");
    await rpc.call("question.dismiss", { threadId, questionId });
    await settle(threadId);
  };

  const summary = [
    groups.attention.length > 0 && `${groups.attention.length} need you`,
    `${groups.running.length} running`,
    `${groups.unseen.length} ready to judge`,
  ]
    .filter(Boolean)
    .join(" · ");

  return (
    <>
      <div className="screen-head">
        <div className="screen-title">
          <h2>Mission Control</h2>
          <p className="screen-sub">{summary}</p>
        </div>
      </div>

      <div className="mc-chips" role="group" aria-label="Projects">
        <button type="button" className="mc-chip" aria-pressed="true">
          All
        </button>
        <button
          type="button"
          className={`mc-chip${openProjectIds.includes(GENERAL_ID) ? " is-open" : ""}`}
          title={`${GENERAL_PROJECT.name} — any folder, any project. No worktree.`}
          onClick={() => onOpenProject(GENERAL_ID)}
        >
          {GENERAL_PROJECT.name}
        </button>
        {projects.map((p) => (
          <span key={p.id} className={`mc-chip mc-chip-project${openProjectIds.includes(p.id) ? " is-open" : ""}`}>
            <button
              type="button"
              className="mc-chip-name"
              title={p.path || "No path set"}
              onClick={() => onOpenProject(p.id)}
            >
              {p.name}
            </button>
            <button
              type="button"
              className="mc-chip-del"
              title="Remove project"
              aria-label={`Remove ${p.name}`}
              onClick={() => void onRemoveProject(p.id).catch(() => undefined)}
            >
              ×
            </button>
          </span>
        ))}
        <button type="button" className="mc-chip mc-chip-add" aria-label="Add project" title="Add project" onClick={onAddProject}>
          +
        </button>
      </div>

      {groups.attention.length > 0 && (
        <section className="super-group">
          <h3 className="super-group-title">Needs you</h3>
          {groups.attention.map((t) => {
            const state = details[t.id];
            const pending = (state?.questions ?? []).filter((q) => q.status === "pending");
            const error = detailErrors[t.id];
            return (
              <section className="mc-ask" key={t.id} aria-label={`Questions in ${titleOf(t)}`}>
                <div className="mc-ask-head">
                  <button
                    type="button"
                    className="mc-ask-title"
                    title={t.firstPrompt || titleOf(t)}
                    onClick={() => onOpenThread(t)}
                  >
                    {titleOf(t)}
                  </button>
                  {projectOf(t) && <span className="super-project">{projectOf(t)}</span>}
                </div>
                {pending.map((q) => (
                  <QuestionCard
                    key={q.questionId}
                    question={q}
                    askedBy={askerName(state?.agents, roleNames, q.agentId)}
                    onAnswer={(selected, text) => answer(t.id, q.questionId, selected, text)}
                    onDismiss={() => dismiss(t.id, q.questionId)}
                  />
                ))}
                {!state && !error && <p className="super-empty">Loading questions…</p>}
                {error && <div className="err-text">Could not load this thread: {error}</div>}
              </section>
            );
          })}
        </section>
      )}

      <section className="super-group">
        <h3 className="super-group-title">Running</h3>
        {groups.running.length === 0 && <p className="super-empty">No threads are running.</p>}
        {groups.running.map((t) => (
          <RunRow key={t.id} thread={t} project={projectOf(t)} store={store} onOpen={onOpenThread} />
        ))}
      </section>

      <section className="super-group">
        <h3 className="super-group-title">Ready to judge</h3>
        {groups.unseen.length === 0 && <p className="super-empty">Nothing finished since you last looked.</p>}
        {groups.unseen.map((t) => (
          <ThreadRow key={t.id} thread={t} dot="succeeded" project={projectOf(t)} onOpen={onOpenThread} />
        ))}
      </section>

      <section className="super-group">
        <h3 className="super-group-title">
          <button
            type="button"
            className="mc-toggle"
            aria-expanded={quietOpen}
            onClick={() => setQuietOpen((open) => !open)}
          >
            {quietOpen ? "▾" : "▸"} Quiet · {groups.quiet.length}
          </button>
        </h3>
        {quietOpen &&
          (groups.quiet.length === 0 ? (
            <p className="super-empty">Nothing to show.</p>
          ) : (
            groups.quiet.map((t) => (
              <ThreadRow key={t.id} thread={t} dot="missing" project={projectOf(t)} onOpen={onOpenThread} />
            ))
          ))}
      </section>
    </>
  );
}

/** A thread that is running: its lead's status and elapsed time. Its status
 * is read from the row store, so a chunk re-renders this line only when the
 * label changes. */
function RunRow({
  thread,
  project,
  store,
  onOpen,
}: {
  thread: ThreadSummary;
  project?: string;
  store: RunStore;
  onOpen: (t: ThreadSummary) => void;
}) {
  const subscribe = useCallback((listener: () => void) => store.subscribe(thread.id, listener), [store, thread.id]);
  const status = useSyncExternalStore(subscribe, () => store.status(thread.id));
  return (
    <button type="button" className="super-row mc-run" title={thread.firstPrompt || titleOf(thread)} onClick={() => onOpen(thread)}>
      <span className="dot running" aria-hidden="true" />
      <span className="super-name">{titleOf(thread)}</span>
      {project && <span className="super-project">{project}</span>}
      <span className="mc-lead">
        {KIND_LABEL[status.kind]}
        {status.detail && <code className="act-detail" title={status.detail}>{status.detail}</code>}
      </span>
      <Elapsed since={store.since(thread.id)} />
    </button>
  );
}

function ThreadRow({
  thread,
  dot,
  project,
  onOpen,
}: {
  thread: ThreadSummary;
  dot: string;
  project?: string;
  onOpen: (t: ThreadSummary) => void;
}) {
  return (
    <button type="button" className="super-row" title={thread.firstPrompt || titleOf(thread)} onClick={() => onOpen(thread)}>
      <span className={`dot ${dot}`} aria-hidden="true" />
      <span className="super-name">{titleOf(thread)}</span>
      {project && <span className="super-project">{project}</span>}
    </button>
  );
}
