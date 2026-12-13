// The thread sidebar: the search box and the project's thread rows. The
// search text lives in threadSearch, shared with the threads screen, so a
// keystroke re-renders the lists that filter by it and nothing else.

import { Fragment, memo, useMemo, useState, type MouseEvent } from "react";
import type { ThreadSummary } from "../../lib/appTypes";
import { soloHue } from "../../lib/soloIdentity";
import { beginThreadDrag, endThreadDrag } from "../../lib/threadDrag";
import { createStore, useStoreField } from "../../lib/store";
import { clickable } from "../../lib/switchProps";
import { MODE_LABEL, MODE_MARK, modeIdentity } from "../../lib/modeStyle";
import { modeOf } from "../../lib/pipeline";
import { arrangeThreads, clusterRows, placeOf, threadSearchScore, visibleThreadRows } from "../../lib/threads";
import { ThreadAge, fmtUpdated } from "../ThreadClock";
import { needsAttention, STATUS_LABEL, threadStatus } from "../../lib/threadStatus";
import { runOfThread, stepProgress, type WorkflowRun } from "../../lib/workflow";

/** The runs in flight by id, shared with the app's one active-runs list. */
const NO_RUNS = new Map<string, WorkflowRun>();

/** The gear a workflow-run row wears. A hex nut: a machine step, not a status
 * dot; the row's own tint says a workflow is running. Shared by the sidebar
 * rows and All threads. */
export function WfGlyph() {
  return (
    <svg viewBox="0 0 24 24" width="11" height="11" aria-hidden="true" focusable="false">
      <path d="M12 2.5 19.5 7v10L12 21.5 4.5 17V7Z" fill="none" stroke="currentColor" strokeWidth="2.4" />
      <circle cx="12" cy="12" r="2.6" fill="currentColor" />
    </svg>
  );
}

/** The thread search text, one for every screen that lists threads. */
export const threadSearch = createStore({ query: "" });
const setQuery = threadSearch.setter("query");

/** The search box. Reads and writes threadSearch only. */
export function ThreadSearch() {
  const threadFilter = useStoreField(threadSearch, "query");
  return (
    <input
      className="thread-filter"
      type="search"
      aria-label="Search threads"
      title="Search threads (/)"
      placeholder="Search threads…  /"
      onKeyDown={(e) => {
        if (e.key === "Escape" && threadFilter) {
          e.stopPropagation();
          setQuery("");
        }
      }}
      value={threadFilter}
      onChange={(e) => setQuery(e.target.value)}
    />
  );
}

/** A project's threads as the lists show them: the tree order, or ranked by
 * the search when there is one. `query` is the trimmed search text. */
export function useProjectThreads(threads: ThreadSummary[], projectId: string | null) {
  const query = useStoreField(threadSearch, "query").trim();
  const projectThreads = useMemo(() => {
    const scoped = threads.filter((t) => placeOf(t) === projectId);
    if (query === "") return arrangeThreads(scoped);
    const ranked: { thread: ThreadSummary; score: number }[] = [];
    for (const thread of scoped) {
      const score = threadSearchScore(thread, query);
      if (score !== null) ranked.push({ thread, score });
    }
    // Array.sort is stable, so equal scores keep the daemon's submission order.
    ranked.sort((a, b) => b.score - a.score);
    return arrangeThreads(ranked.map((r) => r.thread));
  }, [threads, projectId, query]);
  return { projectThreads, query };
}

/** A row's tooltip: the details the one-line row leaves out. */
function rowTitle(t: ThreadSummary, label: string, modeLabel: string, run?: WorkflowRun): string {
  const steps = run ? stepProgress(run) : null;
  const facts = [
    modeLabel,
    label,
    t.stale ? "Stale" : "",
    run ? `Workflow ${run.def.name} — ${run.status}${steps ? `, ${steps.done}/${steps.total} steps` : ""}` : "",
    t.messages > 0 ? `${t.messages} msg${t.messages === 1 ? "" : "s"}` : "",
    t.agents > 0 ? `${t.agents} agent${t.agents === 1 ? "" : "s"}` : "",
    t.autoMode ? "auto" : "",
    fmtUpdated(t.updatedAt) ? `updated ${fmtUpdated(t.updatedAt)}` : "",
  ].filter(Boolean);
  return facts.length > 0 ? `${t.title}\n${facts.join(" · ")}` : t.title;
}

export const ThreadList = memo(function ThreadList({
  threads,
  projectId,
  runsById,
  activeId,
  onSelect,
  onMenu,
  onDelete,
}: {
  threads: ThreadSummary[];
  projectId: string | null;
  /** The runs in flight, by id: a thread showing one wears the workflow look. */
  runsById?: ReadonlyMap<string, WorkflowRun>;
  activeId: string | null;
  onSelect: (id: string) => void;
  onMenu: (t: ThreadSummary, e: MouseEvent) => void;
  onDelete: (t: ThreadSummary) => void;
}) {
  const { projectThreads, query } = useProjectThreads(threads, projectId);
  const sections = useMemo(() => clusterRows(projectThreads), [projectThreads]);
  // Headings appear only once a group exists, so a list with no labels looks as it always did.
  const grouped = sections.some((s) => s.group !== "");
  // Threads whose subthreads are hidden in the sidebar. The row's caret toggles
  // this, so a long tree can be folded away; clicking the row only selects it.
  const runs = runsById ?? NO_RUNS;
  const [collapsedThreads, setCollapsedThreads] = useState<ReadonlySet<string>>(() => new Set());
  const toggleSubthreads = (id: string) =>
    setCollapsedThreads((prev) => {
      const next = new Set(prev);
      if (next.has(id)) next.delete(id);
      else next.add(id);
      return next;
    });

  return (
    <>
      <div className="sidebar-search">
        <ThreadSearch />
      </div>
      <div className="col-body">
        {projectThreads.length === 0 && (
          <div className="empty">
            {query !== "" ? "No threads match that search." : "No threads yet"}
          </div>
        )}
        {sections.map((section) => (
          <Fragment key={section.group}>
            {grouped && (
              <div className="thread-group-head" role="heading" aria-level={3}>
                <span className="thread-group-name">{section.group || "Ungrouped"}</span>
                <span className="thread-group-count">{section.rows.length}</span>
              </div>
            )}
        {visibleThreadRows(section.rows, collapsedThreads, (t) => t.id).map((t) => {
          const status = threadStatus(t);
          const label = STATUS_LABEL[status];
          const attn = needsAttention(status);
          const run = runOfThread(t, runs);
          const steps = run ? stepProgress(run) : null;
          const mode = modeOf(t);
          return (
          <div
            key={t.id}
            className={`thread-row ${t.id === activeId ? "active" : ""}${t.stale ? " stale" : ""}${t.waiting ? " scheduled" : ""}${attn ? " attn" : ""}${run ? " wf-row" : ""}${t.workflow ? " workflow" : ""}${t.harness ? ` solo-identity ${soloHue(t.id)}` : ""} ${modeIdentity(t)}`}
            style={t.depth ? { marginLeft: t.depth * 16 } : undefined}
            {...clickable(() => onSelect(t.id))}
            title={rowTitle(t, label, MODE_LABEL[mode], run)}
            aria-current={t.id === activeId ? "true" : undefined}
            onContextMenu={(e) => onMenu(t, e)}
            draggable
            onDragStart={(e) => beginThreadDrag(e, t.id)}
            onDragEnd={endThreadDrag}
          >
            {t.waiting && (
              <svg className="row-sched-ring" aria-hidden="true" focusable="false">
                <rect x="1" y="1" rx="9" pathLength="100" />
              </svg>
            )}
            <div className="t">
              <span className={`row-dot ${run ? "wf" : status}`} aria-label={label || undefined} />
              <span className="mode-mark" aria-hidden="true">{MODE_MARK[mode]}</span>
              <span className="row-title">{t.title}</span>
              {run && steps && (
                <span className={`row-wf ${run.status}`} title={`${run.def.name} — ${run.status}`}>
                  <WfGlyph />
                  {steps.done}/{steps.total}
                </span>
              )}
              {!run && (t.workflow || t.workflowRun) && (
                <span className="workflow-chip" title="Workflow: its stages run as threads under it">
                  Workflow
                </span>
              )}
              {t.waiting && (
                <span className="row-scheduled" title={`Scheduled — waiting on ${t.waiting.dependsOn.length} thread${t.waiting.dependsOn.length === 1 ? "" : "s"}`}>
                  ◷ {t.waiting.dependsOn.length}
                </span>
              )}
              {t.subthreads > 0 && (
                <button
                  type="button"
                  className="sub-caret"
                  aria-expanded={!collapsedThreads.has(t.id)}
                  aria-label={collapsedThreads.has(t.id) ? "Show subthreads" : "Hide subthreads"}
                  title={collapsedThreads.has(t.id) ? "Show subthreads" : "Hide subthreads"}
                  onClick={(e) => {
                    e.stopPropagation();
                    toggleSubthreads(t.id);
                  }}
                  onKeyDown={(e) => {
                    if (e.key === "Enter" || e.key === " ") {
                      e.preventDefault();
                      e.stopPropagation();
                      toggleSubthreads(t.id);
                    }
                  }}
                >
                  {collapsedThreads.has(t.id) ? "▸" : "▾"} {t.subthreads}
                </button>
              )}
              {t.controlledBy && (
                <button
                  type="button"
                  className="controlled-chip"
                  title={`Relaunched by ${threads.find((c) => c.id === t.controlledBy)?.title ?? t.controlledBy}`}
                  aria-label="Open the controlling thread"
                  onClick={(e) => {
                    e.stopPropagation();
                    if (t.controlledBy) onSelect(t.controlledBy);
                  }}
                  onKeyDown={(e) => {
                    if (e.key === "Enter" || e.key === " ") {
                      e.preventDefault();
                      e.stopPropagation();
                      if (t.controlledBy) onSelect(t.controlledBy);
                    }
                  }}
                >
                  ⌁
                </button>
              )}
              <ThreadAge at={t.updatedAt} />
            </div>
            <button
              type="button"
              className="row-del"
              title={`Delete ${t.title}`}
              aria-label={`Delete ${t.title}`}
              onClick={(e) => {
                e.stopPropagation();
                onDelete(t);
              }}
              onKeyDown={(e) => {
                if (e.key === "Enter" || e.key === " ") e.stopPropagation();
              }}
            >
              ×
            </button>
          </div>
          );
        })}
          </Fragment>
        ))}
      </div>
    </>
  );
});
