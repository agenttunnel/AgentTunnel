import { useCallback, useEffect, useMemo, useRef, useState, type ReactNode } from "react";
import type { Project, ThreadSummary } from "../lib/appTypes";
import { GENERAL_ID, GENERAL_PROJECT, placeOf, threadSearchScore } from "../lib/threads";
import { threadStatus } from "../lib/threadStatus";
import { useDialogFocus } from "../lib/dialogFocus";

/** One group of the super view: threads sharing a lifecycle state. */
export type SuperGroups = {
  attention: ThreadSummary[];
  running: ThreadSummary[];
  unseen: ThreadSummary[];
  quiet: ThreadSummary[];
};

/**
 * groupSuperThreads splits the daemon-wide thread list into the super view's
 * groups, the ones that need you first: threads with an agent question waiting
 * on you, threads with live agents, threads whose newest completed turn ended
 * after the last view, and everything else. Archived threads stay out.
 * Each group sorts by recency (updatedAt desc) unless the caller already ranked
 * the list for a search. Pure, so it is smoke-testable without React.
 */
export function groupSuperThreads(
  threads: ThreadSummary[],
  preserveOrder = false,
): SuperGroups {
  const out: SuperGroups = { attention: [], running: [], unseen: [], quiet: [] };
  for (const t of threads) {
    if (t.archived) continue;
    // threadStatus is the one honest status, so the super view groups a
    // thread exactly where the sidebar and island would flag it — including
    // a review verdict or approval waiting under the folded decisions count.
    // Unseen output is checked on the thread row itself beneath that: a
    // scheduled thread whose finished turn was never read stays in the
    // unseen group ("Finished, not seen yet"), where it sat before, instead
    // of dropping into Quiet because threadStatus ranks waiting higher.
    const s = threadStatus(t);
    if (s === "deciding" || s === "asking") out.attention.push(t);
    else if (s === "running") out.running.push(t);
    else if (t.unseen) out.unseen.push(t);
    else out.quiet.push(t);
  }
  if (!preserveOrder) {
    const byRecency = (a: ThreadSummary, b: ThreadSummary) =>
      (b.updatedAt ?? "").localeCompare(a.updatedAt ?? "");
    out.attention.sort(byRecency);
    out.running.sort(byRecency);
    out.unseen.sort(byRecency);
    out.quiet.sort(byRecency);
  }
  return out;
}

/**
 * defaultNewThreadProject picks the project the all-threads view starts a new
 * thread in: the one the user is working in when it still exists, else the
 * first project, else null (no projects yet). Pure, so it is testable.
 */
export function defaultNewThreadProject(
  projects: Project[],
  preferred?: string | null,
): string | null {
  if (preferred && projects.some((p) => p.id === preferred)) return preferred;
  return projects[0]?.id ?? null;
}

function fmtDate(at?: string): string {
  if (!at) return "";
  const date = new Date(at);
  if (Number.isNaN(date.getTime()) || date.getFullYear() < 1970) return "";
  return date.toLocaleDateString([], { month: "short", day: "numeric", year: "numeric" });
}

const IS_MAC = /Mac|iPhone|iPad|iPod/.test(navigator.userAgent);
/** The modifier the super view's shortcut is named after. */
const ALL_THREADS_MODIFIER = IS_MAC ? "Option" : "Alt";

/**
 * Whether a key event is the all-threads shortcut: Option+Tab on macOS,
 * Alt+Tab elsewhere. Some webviews also expose the Fn key as a modifier, so it
 * works there too when the keyboard reports it.
 */
export function isAllThreadsShortcut(e: KeyboardEvent): boolean {
  if (e.key !== "Tab" || e.metaKey || e.ctrlKey || e.shiftKey || e.isComposing) return false;
  return e.altKey || e.getModifierState("Fn");
}

/** The one-line count the header shows: who needs you, what runs, what is unseen. */
export function superSummary(g: SuperGroups): string {
  const need = g.attention.length;
  return `${need > 0 ? `${need} ${need === 1 ? "needs" : "need"} you · ` : ""}${g.running.length} running · ${g.unseen.length} unseen`;
}

/**
 * NewThreadPicker: a project select and a New thread button. The all-threads
 * page puts it in its header, the overlay in its own row. Starting a thread
 * opens it in that project's thread view, the same composer a project uses.
 */
export function NewThreadPicker({
  projects,
  currentProjectId,
  onNewThread,
}: {
  projects: Project[];
  /** The project the user is working in; the picker starts on it. */
  currentProjectId?: string | null;
  onNewThread: (projectId: string) => void;
}) {
  const [pickedProject, setPickedProject] = useState<string | null>(null);
  // A picked project that was removed falls back to the default.
  const projectId = pickedProject && projects.some((p) => p.id === pickedProject)
    ? pickedProject
    : defaultNewThreadProject(projects, currentProjectId);
  return (
    <>
      <select
        aria-label="Project for the new thread"
        value={projectId ?? ""}
        disabled={projects.length === 0}
        onChange={(e) => setPickedProject(e.target.value)}
      >
        {projects.map((p) => (
          <option key={p.id} value={p.id}>{p.name}</option>
        ))}
      </select>
      <button type="button" disabled={!projectId} onClick={() => projectId && onNewThread(projectId)}>
        New thread
      </button>
    </>
  );
}

/** A row's live state: questions waiting on you, then running agents. */
function ThreadState({ t }: { t: ThreadSummary }) {
  const asks = t.pendingQuestions ?? 0;
  const running = t.runningAgents ?? 0;
  return (
    <>
      {asks > 0 && (
        <span className="super-state ask" title="Agent questions waiting on you">
          ? {asks} {asks === 1 ? "question" : "questions"}
        </span>
      )}
      {running > 0 && (
        <span className="super-state run" title="Agents running now">
          {running} running
        </span>
      )}
    </>
  );
}

type GroupSpec = {
  key: keyof SuperGroups;
  title: string;
  empty: string;
  dot: string;
};

const GROUPS: GroupSpec[] = [
  { key: "attention", title: "Needs you", empty: "", dot: "attention" },
  { key: "running", title: "Running", empty: "No threads are running.", dot: "running" },
  { key: "unseen", title: "Finished, not seen yet", empty: "You've seen every finished thread.", dot: "succeeded" },
  { key: "quiet", title: "Quiet", empty: "Nothing to show.", dot: "missing" },
];

/** The quiet group can run to hundreds of threads; show this many, then ask. */
const QUIET_PAGE = 50;

/**
 * AllThreads is the cross-project thread list both the overlay and the page
 * render: search and the grouped rows. Starting a thread is the caller's
 * NewThreadPicker. Data comes from App's thread.changed-driven reload.
 * Option/Alt+Tab steps through the rows.
 */
export function AllThreads({
  threads,
  projects,
  initialThreadId,
  onOpen,
  newThread,
  autoFocus = true,
}: {
  threads: ThreadSummary[];
  projects: Project[];
  /** The row to highlight first, when a thread was open behind the view. */
  initialThreadId?: string | null;
  onOpen: (t: ThreadSummary) => void;
  /** Where a new thread starts, shown under the search (the overlay's picker). */
  newThread?: ReactNode;
  autoFocus?: boolean;
}) {
  const [search, setSearch] = useState("");
  const [cursor, setCursor] = useState<string | null>(initialThreadId ?? null);
  const [quietShown, setQuietShown] = useState(QUIET_PAGE);
  const searchRef = useRef<HTMLInputElement>(null);
  const names = useMemo(
    () => new Map<string, string>([[GENERAL_ID, GENERAL_PROJECT.name], ...projects.map((p): [string, string] => [p.id, p.name])]),
    [projects],
  );
  const query = search.trim();

  const matches = useMemo(() => {
    if (!query) return threads;
    const ranked: { thread: ThreadSummary; score: number }[] = [];
    for (const t of threads) {
      const place = placeOf(t);
      const project = place ? names.get(place) : undefined;
      const score = threadSearchScore(t, query, project);
      if (score !== null) ranked.push({ thread: t, score });
    }
    ranked.sort((a, b) => b.score - a.score);
    return ranked.map((r) => r.thread);
  }, [threads, names, query]);

  const groups = useMemo(
    () => groupSuperThreads(matches, query !== ""),
    [matches, query],
  );
  // A search shows every match; the quiet pile is capped only when browsing.
  const quiet = query === "" ? groups.quiet.slice(0, quietShown) : groups.quiet;
  const rows = useMemo(
    () => [...groups.attention, ...groups.running, ...groups.unseen, ...quiet],
    [groups, quiet],
  );
  // A search can hide the thread the cursor was on; fall back to the first row.
  const cursorId = cursor && rows.some((t) => t.id === cursor) ? cursor : rows[0]?.id ?? null;
  // Native key repeat can deliver several Tab presses before React re-renders;
  // read the latest cursor synchronously so every press advances one row.
  const cursorRef = useRef(cursorId);
  cursorRef.current = cursorId;

  useEffect(() => {
    if (autoFocus) searchRef.current?.focus();
  }, [autoFocus]);

  const cycle = useCallback(
    (dir: 1 | -1) => {
      if (rows.length === 0) return;
      const at = rows.findIndex((t) => t.id === cursorRef.current);
      const next = rows[(at + dir + rows.length) % rows.length];
      cursorRef.current = next.id;
      setCursor(next.id);
      // The next row is already rendered, so move focus with the highlight and
      // Enter/Space opens it once the shortcut is released.
      const el = document.getElementById(`super-row-${next.id}`);
      el?.focus();
      el?.scrollIntoView({ block: "nearest" });
    },
    [rows],
  );

  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      if (!isAllThreadsShortcut(e)) return;
      e.preventDefault();
      cycle(1);
    };
    window.addEventListener("keydown", onKey, true);
    return () => window.removeEventListener("keydown", onKey, true);
  }, [cycle]);

  return (
    <>
      <div className="super-summary">{superSummary(groups)}</div>
      <div className="super-search">
        <input
          ref={searchRef}
          className="thread-filter"
          type="search"
          placeholder="Search threads…"
          aria-label="Search all threads"
          value={search}
          onChange={(e) => setSearch(e.target.value)}
        />
        <span className="super-search-hint" aria-hidden="true">
          <kbd>{ALL_THREADS_MODIFIER}</kbd>+<kbd>Tab</kbd> cycles
        </span>
      </div>
      {newThread}
      <div className="super-body">
        {query !== "" && matches.length === 0 && (
          <p className="super-empty super-no-match">No threads match that search.</p>
        )}
        {GROUPS.map((g) => {
          const groupRows = g.key === "quiet" ? quiet : groups[g.key];
          // "Needs you" shows only when something does.
          if ((query !== "" || g.key === "attention") && groupRows.length === 0) return null;
          return (
            <section className="super-group" key={g.key}>
              <h3 className="super-group-title">{g.title}</h3>
              {groupRows.length === 0 && <p className="super-empty">{g.empty}</p>}
              {groupRows.map((t) => {
                const active = t.id === cursorId;
                return (
                  <button
                    key={t.id}
                    id={`super-row-${t.id}`}
                    type="button"
                    className={`super-row${active ? " is-cursor" : ""}`}
                    aria-current={active ? "true" : undefined}
                    onClick={() => onOpen(t)}
                    title={t.firstPrompt || t.title || "Untitled thread"}
                  >
                    <span className={`dot ${g.dot}`} aria-hidden="true" />
                    <span className="super-name">{t.title || "Untitled thread"}</span>
                    {placeOf(t) && (
                      <span className="super-project">{names.get(placeOf(t) ?? "") ?? placeOf(t)}</span>
                    )}
                    {t.parentThreadId && <span className="super-parent">subthread</span>}
                    <ThreadState t={t} />
                    <span className="super-meta">
                      {t.messages} messages · {t.agents} agents
                      {fmtDate(t.updatedAt) && ` · ${fmtDate(t.updatedAt)}`}
                    </span>
                  </button>
                );
              })}
              {g.key === "quiet" && query === "" && groups.quiet.length > quiet.length && (
                <button type="button" className="super-more" onClick={() => setQuietShown((n) => n + QUIET_PAGE)}>
                  Show {Math.min(QUIET_PAGE, groups.quiet.length - quiet.length)} more of {groups.quiet.length - quiet.length}
                </button>
              )}
            </section>
          );
        })}
      </div>
    </>
  );
}

/**
 * SuperView: the all-threads view as an overlay, the quick answer to "what is
 * running and what finished while I was away". Esc closes, backdrop click
 * closes, a row opens the thread.
 */
export function SuperView({
  threads,
  projects,
  initialThreadId,
  currentProjectId,
  onOpen,
  onNewThread,
  onClose,
}: {
  threads: ThreadSummary[];
  projects: Project[];
  initialThreadId?: string | null;
  currentProjectId?: string | null;
  onOpen: (t: ThreadSummary) => void;
  onNewThread: (projectId: string) => void;
  onClose: () => void;
}) {
  const boxRef = useDialogFocus<HTMLDivElement>();

  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      if (e.key !== "Escape" || e.isComposing) return;
      e.preventDefault();
      onClose();
    };
    window.addEventListener("keydown", onKey, true);
    return () => window.removeEventListener("keydown", onKey, true);
  }, [onClose]);

  return (
    <div className="overlay super-overlay" onClick={onClose}>
      <div
        ref={boxRef}
        className="sheet super-sheet"
        role="dialog"
        aria-modal="true"
        aria-label="All threads across projects"
        tabIndex={-1}
        onClick={(e) => e.stopPropagation()}
      >
        <div className="sheet-head">
          <strong>All threads</strong>
          <span className="super-sub" />
          <button onClick={onClose}>Close</button>
        </div>
        <AllThreads
          threads={threads}
          projects={projects}
          initialThreadId={initialThreadId}
          onOpen={onOpen}
          newThread={
            <div className="super-new">
              <NewThreadPicker projects={projects} currentProjectId={currentProjectId} onNewThread={onNewThread} />
            </div>
          }
        />
      </div>
    </div>
  );
}
