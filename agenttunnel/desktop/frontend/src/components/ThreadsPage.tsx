// The all-threads page: the composer page's shape with every project's threads
// beside it. Running threads sit above the rest. The composer starts a thread
// in the project picked here (asked first) and sends the text; the thread opens beside this
// list, not in the project's own view.

import { memo, useEffect, useLayoutEffect, useMemo, useRef, useState, type ReactNode } from "react";
import type { Project, ThreadSummary } from "../lib/appTypes";
import { soloHue } from "../lib/soloIdentity";
import { GENERAL_ID, GENERAL_PROJECT, placeOf, threadSearchScore } from "../lib/threads";
import { needsAttention, STATUS_LABEL, threadStatus } from "../lib/threadStatus";
import { runOfThread, stepProgress, type WorkflowRun } from "../lib/workflow";
import { WfGlyph } from "./Sidebar/ThreadList";
import { STARTERS } from "./EmptyChat";
import { ALT, MOD } from "../lib/navKeys";
import { isAllThreadsShortcut } from "./SuperView";
import { ThreadAge } from "./ThreadClock";

/** The rest of the threads can run to hundreds; show this many, then ask. */
const REST_PAGE = 60;

/**
 * splitRunning divides the list into threads with live agents or in-flight
 * workflow runs and everything else. Archived threads stay out. Each side
 * sorts newest first unless the caller already ranked the list for a search.
 * Pure, so it is testable.
 */
export function splitRunning(
  threads: ThreadSummary[],
  preserveOrder = false,
  runOf?: (t: ThreadSummary) => WorkflowRun | undefined,
): { running: ThreadSummary[]; rest: ThreadSummary[] } {
  const running: ThreadSummary[] = [];
  const rest: ThreadSummary[] = [];
  for (const t of threads) {
    if (t.archived) continue;
    if ((t.runningAgents ?? 0) > 0 || runOf?.(t)) running.push(t);
    else rest.push(t);
  }
  if (!preserveOrder) {
    const byRecency = (a: ThreadSummary, b: ThreadSummary) => (b.updatedAt ?? "").localeCompare(a.updatedAt ?? "");
    running.sort(byRecency);
    rest.sort(byRecency);
  }
  return { running, rest };
}

const rowId = (id: string) => `threads-row-${id}`;

/** The tips the empty pane cycles through, one at a time. */
const HINTS: ReactNode[] = [
  <>Press <kbd>{MOD}N</kbd> to create a new thread</>,
  <>Click a thread on the left to pick up where you left off</>,
  <><kbd>{ALT}Tab</kbd> steps through your threads</>,
  <><kbd>{MOD}K</kbd> jumps anywhere</>,
];
const HINT_MS = 4500;

/** The page's first screen: nothing to fill in yet, just a tip that changes. */
function IdleHints({ onNew }: { onNew: () => void }) {
  const [at, setAt] = useState(0);
  useEffect(() => {
    const id = window.setInterval(() => setAt((n) => (n + 1) % HINTS.length), HINT_MS);
    return () => window.clearInterval(id);
  }, []);
  return (
    <div className="threads-idle">
      <img src="/brand-mark.svg" alt="" />
      {/* The key restarts the fade-in, so each tip arrives the same way. */}
      <p key={at} className="threads-hint" aria-live="polite">
        {HINTS[at]}
      </p>
      <button type="button" onClick={onNew}>
        New thread
      </button>
    </div>
  );
}

function PageRow({
  t,
  active,
  project,
  runsById,
  onOpen,
}: {
  t: ThreadSummary;
  active?: boolean;
  project?: string;
  runsById: ReadonlyMap<string, WorkflowRun>;
  onOpen: (t: ThreadSummary) => void;
}) {
  const status = threadStatus(t);
  const asks = t.pendingQuestions ?? 0;
  const tint = t.harness ? ` solo-identity ${soloHue(t.id)}` : "";
  const run = runOfThread(t, runsById);
  const steps = run ? stepProgress(run) : null;
  return (
    <button
      id={rowId(t.id)}
      type="button"
      className={`thread-row threads-row${active ? " active" : ""}${needsAttention(status) ? " attn" : ""}${run ? " wf-row" : ""}${tint}`}
      aria-current={active ? "true" : undefined}
      title={t.firstPrompt || t.title}
      onClick={() => onOpen(t)}
    >
      <div className="t">
        <span className={`row-dot ${run ? "wf" : status}`} aria-label={STATUS_LABEL[status] || undefined} />
        <span className="row-title">{t.title || "Untitled thread"}</span>
        {run && steps && (
          <span className={`row-wf ${run.status}`} title={`${run.def.name} — ${run.status}`}>
            <WfGlyph />
            {steps.done}/{steps.total}
          </span>
        )}
        {asks > 0 && <span className="super-state ask">? {asks}</span>}
        <ThreadAge at={t.updatedAt} />
      </div>
      {project && <div className="threads-row-project">{project}</div>}
    </button>
  );
}

/**
 * ThreadsSide is the cross-project thread list: search, running threads first,
 * then the rest. The all-threads page and an open thread's sidebar share it, so
 * a thread opened from All threads keeps its list.
 */
export const ThreadsSide = memo(function ThreadsSide({
  threads,
  projects,
  runsById,
  activeId,
  onOpen,
}: {
  threads: ThreadSummary[];
  projects: Project[];
  /** The runs in flight by id: a thread showing one is a running row. */
  runsById: ReadonlyMap<string, WorkflowRun>;
  activeId?: string | null;
  onOpen: (t: ThreadSummary) => void;
}) {
  const [query, setQuery] = useState("");
  const [restShown, setRestShown] = useState(REST_PAGE);
  const names = useMemo(
    () => new Map<string, string>([[GENERAL_ID, GENERAL_PROJECT.name], ...projects.map((p): [string, string] => [p.id, p.name])]),
    [projects],
  );
  const q = query.trim();

  const matches = useMemo(() => {
    if (!q) return threads;
    const ranked: { thread: ThreadSummary; score: number }[] = [];
    for (const t of threads) {
      const place = placeOf(t);
      const score = threadSearchScore(t, q, place ? names.get(place) : undefined);
      if (score !== null) ranked.push({ thread: t, score });
    }
    ranked.sort((a, b) => b.score - a.score);
    return ranked.map((r) => r.thread);
  }, [threads, names, q]);

  const { running, rest } = useMemo(
    () => splitRunning(matches, q !== "", (t) => runOfThread(t, runsById)),
    [matches, q, runsById],
  );
  const restVisible = q === "" ? rest.slice(0, restShown) : rest;

  // Option/Alt+Tab steps through the rows, as it does on the other screens.
  const rowsRef = useRef<ThreadSummary[]>([]);
  rowsRef.current = [...running, ...restVisible];
  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      if (!isAllThreadsShortcut(e)) return;
      e.preventDefault();
      const ids = rowsRef.current.map((t) => rowId(t.id));
      if (ids.length === 0) return;
      const at = ids.indexOf(document.activeElement?.id ?? "");
      const el = document.getElementById(ids[(at + 1) % ids.length]);
      el?.focus();
      el?.scrollIntoView({ block: "nearest" });
    };
    window.addEventListener("keydown", onKey, true);
    return () => window.removeEventListener("keydown", onKey, true);
  }, []);

  return (
    <>
      <div className="sidebar-search">
        <input
          className="thread-filter"
          type="search"
          aria-label="Search all threads"
          placeholder="Search threads…"
          value={query}
          onChange={(e) => setQuery(e.target.value)}
        />
      </div>
      <div className="threads-list">
        {running.length === 0 && rest.length === 0 && (
          <div className="empty">{q !== "" ? "No threads match that search." : "No threads yet."}</div>
        )}
        {running.length > 0 && (
          <section className="threads-group">
            <h3 className="threads-group-title">
              Running <span className="home-block-count">{running.length}</span>
            </h3>
            {running.map((t) => (
              <PageRow key={t.id} t={t} active={t.id === activeId} project={names.get(placeOf(t) ?? "")} runsById={runsById} onOpen={onOpen} />
            ))}
          </section>
        )}
        {rest.length > 0 && (
          <section className="threads-group">
            <h3 className="threads-group-title">
              Threads <span className="home-block-count">{rest.length}</span>
            </h3>
            {restVisible.map((t) => (
              <PageRow key={t.id} t={t} active={t.id === activeId} project={names.get(placeOf(t) ?? "")} runsById={runsById} onOpen={onOpen} />
            ))}
            {q === "" && rest.length > restVisible.length && (
              <button type="button" className="super-more" onClick={() => setRestShown((n) => n + REST_PAGE)}>
                Show {Math.min(REST_PAGE, rest.length - restVisible.length)} more of {rest.length - restVisible.length}
              </button>
            )}
          </section>
        )}
      </div>
    </>
  );
});

export const ThreadsPage = memo(function ThreadsPage({
  threads,
  projects,
  runsById,
  onOpen,
  onStart,
  startNew = false,
}: {
  threads: ThreadSummary[];
  projects: Project[];
  /** The runs in flight by id, shared with the app's one active-runs list. */
  runsById: ReadonlyMap<string, WorkflowRun>;
  /** Open on the project step, not the tips (arriving from a thread's New thread). */
  startNew?: boolean;
  onOpen: (t: ThreadSummary) => void;
  /** Starts a thread in the project with the prompt in its composer; the caller opens it. */
  onStart: (projectId: string, prompt: string) => void | Promise<void>;
}) {
  const [text, setText] = useState("");
  // A new thread asks for its project first, then shows the composer. With a
  // single project there is nothing to choose, so it opens on the composer.
  const [picked, setPicked] = useState<string | null>(null);
  // The page opens on tips; a new thread (button or Mod+N) starts the steps.
  const [open, setOpen] = useState(startNew);
  const [filter, setFilter] = useState("");
  const taRef = useRef<HTMLTextAreaElement>(null);
  // A picked project that was removed asks again.
  const project = projects.find((p) => p.id === picked) ?? (projects.length === 1 ? projects[0] : null);
  const projectId = project?.id ?? null;
  const shown = useMemo(() => {
    const q = filter.trim().toLowerCase();
    return q ? projects.filter((p) => `${p.name} ${p.path}`.toLowerCase().includes(q)) : projects;
  }, [projects, filter]);

  // Focus follows the step: the composer once a project is set.
  useEffect(() => {
    if (open && projectId) taRef.current?.focus();
  }, [open, projectId]);
  // Mod+N starts a new thread from anywhere on the page; Esc leaves the project
  // step for the tips.
  const projectStep = open && !project;
  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      if ((e.metaKey || e.ctrlKey) && !e.altKey && !e.shiftKey && e.key.toLowerCase() === "n") {
        e.preventDefault();
        setPicked(null);
        setFilter("");
        setOpen(true);
      } else if (e.key === "Escape" && projectStep && !e.isComposing) {
        setOpen(false);
      }
    };
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, [projectStep]);
  // One line to start; the box grows with the text up to its max-height.
  useLayoutEffect(() => {
    const el = taRef.current;
    if (!el) return;
    el.style.height = "auto";
    el.style.height = `${el.scrollHeight}px`;
  }, [text]);

  const canSend = !!projectId && text.trim() !== "";
  // Holding Enter repeats the key; one send creates one thread. The flag clears
  // when the start settles, and the page is gone by then on success.
  const starting = useRef(false);
  const send = () => {
    if (!canSend || !projectId || starting.current) return;
    starting.current = true;
    void Promise.resolve(onStart(projectId, text.trim())).finally(() => {
      starting.current = false;
    });
  };

  return (
    <div className="threads-page">
      <aside className="threads-side" aria-label="Threads in every project">
        <ThreadsSide threads={threads} projects={projects} runsById={runsById} onOpen={onOpen} />
      </aside>

      <section className="threads-main">
        {!open ? (
          <IdleHints onNew={() => setOpen(true)} />
        ) : !project ? (
          <div className="threads-pick">
            <div className="stream-empty empty-chat threads-intro">
              <img src="/brand-mark.svg" alt="" />
              <div className="stream-empty-title">Which project?</div>
              <div className="stream-empty-sub">
                {projects.length === 0
                  ? "Open a project first. A thread runs in a project."
                  : "Pick where the new thread runs."}
              </div>
            </div>
            {projects.length > 6 && (
              <input
                className="thread-filter threads-pick-filter"
                type="search"
                aria-label="Filter projects"
                placeholder="Filter projects…"
                autoFocus
                value={filter}
                onChange={(e) => setFilter(e.target.value)}
                onKeyDown={(e) => {
                  if (e.key === "Enter" && shown.length > 0) setPicked(shown[0].id);
                }}
              />
            )}
            <div className="threads-pick-list" role="list" aria-label="Projects">
              {shown.map((p) => (
                <button
                  key={p.id}
                  type="button"
                  role="listitem"
                  className="threads-pick-item"
                  title={p.path || p.name}
                  onClick={() => setPicked(p.id)}
                >
                  <span className="threads-pick-name">{p.name}</span>
                  <span className="threads-pick-path">{p.path}</span>
                </button>
              ))}
              {projects.length > 0 && shown.length === 0 && <div className="empty">No project matches that.</div>}
            </div>
          </div>
        ) : (
          <div className="threads-start">
            <div className="stream-empty empty-chat threads-intro">
              <img src="/brand-mark.svg" alt="" />
              <div className="stream-empty-title">What should we work on?</div>
              <div className="stream-empty-sub">Describe the task. It runs in the project you picked.</div>
            </div>
            <div className="composer threads-composer">
              <div className="box">
                <textarea
                  ref={taRef}
                  rows={1}
                  value={text}
                  placeholder="Describe the task…"
                  aria-label="Prompt for the new thread"
                  onChange={(e) => setText(e.target.value)}
                  onKeyDown={(e) => {
                    if (e.key === "Enter" && !e.shiftKey && !e.nativeEvent.isComposing) {
                      e.preventDefault();
                      send();
                    }
                  }}
                />
                <div className="composer-actions">
                  <button
                    type="button"
                    className="composer-send"
                    aria-label="Start thread"
                    title="Start thread (Enter)"
                    disabled={!canSend}
                    onClick={send}
                  >
                    <svg viewBox="0 0 24 24" width="14" height="14" fill="none" stroke="currentColor" strokeWidth="2.2" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
                      <path d="M12 19V5M5 12l7-7 7 7" />
                    </svg>
                  </button>
                </div>
              </div>
              <div className="composer-foot">
                {projects.length > 1 ? (
                  <button
                    type="button"
                    className="threads-project-chip"
                    title="Pick a different project"
                    onClick={() => setPicked(null)}
                  >
                    <span aria-hidden="true">‹</span> {project.name}
                  </button>
                ) : (
                  <span className="threads-project-chip static">{project.name}</span>
                )}
                <span className="composer-hint" aria-hidden="true">
                  <kbd>Enter</kbd> start · <kbd>Shift</kbd><kbd>Enter</kbd> newline
                </span>
              </div>
            </div>
            <div className="starters threads-starters" role="list" aria-label="Starter prompts">
              {STARTERS.map((s) => (
                <button
                  key={s}
                  type="button"
                  role="listitem"
                  className="starter"
                  onClick={() => {
                    setText(s);
                    taRef.current?.focus();
                  }}
                >
                  {s}
                </button>
              ))}
            </div>
          </div>
        )}
      </section>
    </div>
  );
});
