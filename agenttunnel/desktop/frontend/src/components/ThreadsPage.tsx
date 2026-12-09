// The all-threads page: the composer page's shape with every project's threads
// beside it. Running threads sit above the rest. The composer starts a thread
// in the project picked here, with the text waiting in that thread's composer.

import { memo, useEffect, useMemo, useRef, useState } from "react";
import type { Project, ThreadSummary } from "../App";
import { soloHue } from "../lib/soloIdentity";
import { GENERAL_ID, GENERAL_PROJECT, placeOf, threadSearchScore } from "../lib/threads";
import { needsAttention, STATUS_LABEL, threadStatus } from "../lib/threadStatus";
import { Dropdown, type DropdownOption } from "./Dropdown";
import { STARTERS } from "./EmptyChat";
import { defaultNewThreadProject, isAllThreadsShortcut } from "./SuperView";
import { ThreadAge } from "./ThreadClock";

/** The rest of the threads can run to hundreds; show this many, then ask. */
const REST_PAGE = 60;

/**
 * splitRunning divides the list into threads with live agents and everything
 * else. Archived threads stay out. Each side sorts newest first unless the
 * caller already ranked the list for a search. Pure, so it is testable.
 */
export function splitRunning(
  threads: ThreadSummary[],
  preserveOrder = false,
): { running: ThreadSummary[]; rest: ThreadSummary[] } {
  const running: ThreadSummary[] = [];
  const rest: ThreadSummary[] = [];
  for (const t of threads) {
    if (t.archived) continue;
    if ((t.runningAgents ?? 0) > 0) running.push(t);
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

function PageRow({ t, project, onOpen }: { t: ThreadSummary; project?: string; onOpen: (t: ThreadSummary) => void }) {
  const status = threadStatus(t);
  const asks = t.pendingQuestions ?? 0;
  const tint = t.harness ? ` solo-identity ${soloHue(t.id)}` : "";
  return (
    <button
      id={rowId(t.id)}
      type="button"
      className={`thread-row threads-row${needsAttention(status) ? " attn" : ""}${tint}`}
      title={t.firstPrompt || t.title}
      onClick={() => onOpen(t)}
    >
      <div className="t">
        <span className={`row-dot ${status}`} aria-label={STATUS_LABEL[status] || undefined} />
        <span className="row-title">{t.title || "Untitled thread"}</span>
        {asks > 0 && <span className="super-state ask">? {asks}</span>}
        <ThreadAge at={t.updatedAt} />
      </div>
      {project && <div className="threads-row-project">{project}</div>}
    </button>
  );
}

export const ThreadsPage = memo(function ThreadsPage({
  threads,
  projects,
  onOpen,
  onStart,
}: {
  threads: ThreadSummary[];
  projects: Project[];
  onOpen: (t: ThreadSummary) => void;
  /** Starts a thread in the project with the prompt in its composer; the caller opens it. */
  onStart: (projectId: string, prompt: string) => void | Promise<void>;
}) {
  const [query, setQuery] = useState("");
  const [restShown, setRestShown] = useState(REST_PAGE);
  const [text, setText] = useState("");
  const [picked, setPicked] = useState<string | null>(null);
  const taRef = useRef<HTMLTextAreaElement>(null);
  const names = useMemo(
    () => new Map<string, string>([[GENERAL_ID, GENERAL_PROJECT.name], ...projects.map((p): [string, string] => [p.id, p.name])]),
    [projects],
  );
  const projectOptions = useMemo<DropdownOption[]>(
    () => projects.map((p) => ({ value: p.id, label: p.name })),
    [projects],
  );
  // A picked project that was removed falls back to the default.
  const projectId = picked && projects.some((p) => p.id === picked) ? picked : defaultNewThreadProject(projects);
  const q = query.trim();

  useEffect(() => {
    taRef.current?.focus();
  }, []);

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

  const { running, rest } = useMemo(() => splitRunning(matches, q !== ""), [matches, q]);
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
                <PageRow key={t.id} t={t} project={names.get(placeOf(t) ?? "")} onOpen={onOpen} />
              ))}
            </section>
          )}
          {rest.length > 0 && (
            <section className="threads-group">
              <h3 className="threads-group-title">
                Threads <span className="home-block-count">{rest.length}</span>
              </h3>
              {restVisible.map((t) => (
                <PageRow key={t.id} t={t} project={names.get(placeOf(t) ?? "")} onOpen={onOpen} />
              ))}
              {q === "" && rest.length > restVisible.length && (
                <button type="button" className="super-more" onClick={() => setRestShown((n) => n + REST_PAGE)}>
                  Show {Math.min(REST_PAGE, rest.length - restVisible.length)} more of {rest.length - restVisible.length}
                </button>
              )}
            </section>
          )}
        </div>
      </aside>

      <section className="threads-main">
        <div className="stream-empty empty-chat threads-start">
          <img src="/brand-mark.svg" alt="" />
          <div className="stream-empty-title">What should we work on?</div>
          <div className="stream-empty-sub">
            {projects.length === 0
              ? "Open a project first. A thread runs in a project."
              : "Describe the task. The thread starts in the project you pick."}
          </div>
          <div className="composer threads-composer">
            <div className="box">
              <textarea
                ref={taRef}
                rows={3}
                value={text}
                disabled={projects.length === 0}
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
              <div className="threads-project" title="The project the thread starts in">
                <Dropdown
                  value={projectId ?? ""}
                  options={projectOptions}
                  onChange={setPicked}
                  placeholder="Choose a project"
                  searchable
                  disabled={projects.length === 0}
                />
              </div>
              <span className="composer-hint" aria-hidden="true">
                <kbd>Enter</kbd> start · <kbd>Shift</kbd><kbd>Enter</kbd> newline
              </span>
            </div>
          </div>
          <div className="starters" role="list" aria-label="Starter prompts">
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
      </section>
    </div>
  );
});
