// Thread-list layout and search: pure data, no React. A subthread sits directly
// under the thread that started it, one level deeper. A stage sits directly
// under its workflow: the thread showing the run that opened it, or for a
// hand-driven pipeline its first stage. The daemon
// already sorts the list by submission time, newest first; this keeps that
// order among siblings and only moves the subthreads and stages.

import { fuzzyScore } from "./fuzzy";

/** A thread row with its depth in the tree (0 at the top level), how many
 * threads sit directly under it, and whether it is a workflow: the first stage
 * of a pipeline that has stages under it. */
export type ThreadRow<T> = T & { depth: number; subthreads: number; workflow: boolean };

/**
 * The thread showing the workflow run a thread's work belongs to: its own
 * stage link, or the nearest one up its subthread and pipeline ancestors, so a
 * stage's subthreads and hand-driven follow-ups lead back too. Null outside a
 * workflow, or when that thread is not in the list.
 */
export function workflowOf<T extends Linked>(t: T, byId: ReadonlyMap<string, T>): T | null {
  const seen = new Set<string>();
  for (let cur: T | undefined = t; cur && !seen.has(cur.id); ) {
    seen.add(cur.id);
    if (cur.workflowFrom) {
      const host = byId.get(cur.workflowFrom);
      return host && host.id !== t.id ? host : null;
    }
    const up: string | undefined = cur.parentThreadId ?? cur.pipelineFrom;
    cur = up ? byId.get(up) : undefined;
  }
  return null;
}

type Linked = { id: string; parentThreadId?: string; pipelineFrom?: string; workflowFrom?: string };

/**
 * The first stage of the pipeline a thread belongs to, walking back through
 * pipelineFrom while the earlier stage is in the list. Null when the thread is
 * that first stage, or its earlier stages are all outside the list.
 */
function pipelineRootOf<T extends { id: string; pipelineFrom?: string }>(t: T, byId: Map<string, T>): T | null {
  let root: T | null = null;
  const seen = new Set<string>([t.id]);
  let cur = t;
  while (cur.pipelineFrom) {
    const prev = byId.get(cur.pipelineFrom);
    if (!prev || seen.has(prev.id)) break;
    seen.add(prev.id);
    root = cur = prev;
  }
  return root;
}

/**
 * The rows the sidebar shows: a collapsed thread's subthreads, at any depth,
 * are left out. Rows arrive depth-first, so a collapsed row hides everything
 * after it that is deeper, up to the next row at its own level.
 */
export function visibleThreadRows<T>(rows: ThreadRow<T>[], collapsed: ReadonlySet<string>, idOf: (t: T) => string): ThreadRow<T>[] {
  const out: ThreadRow<T>[] = [];
  let hideBelow: number | null = null;
  for (const row of rows) {
    if (hideBelow !== null) {
      if (row.depth > hideBelow) continue;
      hideBelow = null;
    }
    out.push(row);
    if (row.subthreads > 0 && collapsed.has(idOf(row))) hideBelow = row.depth;
  }
  return out;
}

/**
 * Orders threads so each subthread follows its parent, indented, and each
 * pipeline stage follows its workflow. A subthread whose parent is not in the
 * list (filtered out, or deleted) shows at the top level, so no thread is ever
 * hidden by the tree.
 */
export function arrangeThreads<T extends Linked>(
  list: T[],
): ThreadRow<T>[] {
  const ids = new Set(list.map((t) => t.id));
  const byId = new Map(list.map((t) => [t.id, t]));
  const children = new Map<string, T[]>();
  const workflows = new Set<string>();
  const roots: T[] = [];
  for (const t of list) {
    // A thread that started a subthread is that subthread's parent; a stage has
    // no parent of its own, so it hangs under its workflow.
    const stageOf = t.parentThreadId ? null : (workflowOf(t, byId) ?? pipelineRootOf(t, byId));
    if (stageOf) workflows.add(stageOf.id);
    const parent = t.parentThreadId ?? stageOf?.id;
    if (parent && parent !== t.id && ids.has(parent)) {
      const siblings = children.get(parent) ?? [];
      siblings.push(t);
      children.set(parent, siblings);
    } else {
      roots.push(t);
    }
  }

  const out: ThreadRow<T>[] = [];
  const placed = new Set<string>();
  const place = (t: T, depth: number) => {
    if (placed.has(t.id)) return;
    placed.add(t.id);
    out.push({
      ...t,
      depth,
      subthreads: children.get(t.id)?.length ?? 0,
      workflow: workflows.has(t.id),
    });
    for (const child of children.get(t.id) ?? []) place(child, depth + 1);
  };
  for (const t of roots) place(t, 0);
  // A parent cycle could leave threads unreached from any root; surface them at
  // the top level rather than dropping them.
  for (const t of list) place(t, 0);
  return out;
}

/** One group's rows in the sidebar. The ungrouped section has an empty group. */
export type ThreadSection<T> = { group: string; rows: ThreadRow<T>[] };

/**
 * Splits arranged rows into group sections. Ungrouped threads come first, then
 * each named group in the order its first thread appears, so the daemon's
 * recency order survives. A subthread stays with the top-level thread it sits
 * under, whatever group the subthread itself carries. Rows arrive depth-first,
 * so a row deeper than the top level belongs to the row before it.
 */
export function clusterRows<T extends { group?: string }>(rows: ThreadRow<T>[]): ThreadSection<T>[] {
  const sections = new Map<string, ThreadRow<T>[]>();
  let group = "";
  for (const row of rows) {
    if (row.depth === 0) group = row.group ?? "";
    let list = sections.get(group);
    if (!list) sections.set(group, (list = []));
    list.push(row);
  }
  const ungrouped = sections.get("");
  const named = [...sections].filter(([g]) => g !== "").map(([group, rows]) => ({ group, rows }));
  return ungrouped ? [{ group: "", rows: ungrouped }, ...named] : named;
}

/** The thread fields search reads. The project name is passed separately so a
 * single-project list (the sidebar) can leave it out and avoid repeating it on
 * every row. */
export type SearchableThread = {
  title: string;
  firstPrompt?: string;
};

// A prompt hit must be stronger than a title hit to win, so a thread whose
// title matches leads a thread that only mentions the query in its prompt. The
// project name is a looser signal: useful across projects, never enough on its
// own to outrank a title.
const PROMPT_WEIGHT = 0.7;
const PROJECT_WEIGHT = 0.6;

/**
 * The best fuzzy match of `query` in a thread's title, first prompt, or project
 * name. Null means the thread does not match.
 */
export function threadSearchScore(
  t: SearchableThread,
  query: string,
  projectName?: string,
): number | null {
  const title = fuzzyScore(query, t.title);
  const prompt = t.firstPrompt ? fuzzyScore(query, t.firstPrompt) : null;
  const project = projectName ? fuzzyScore(query, projectName) : null;
  if (title === null && prompt === null && project === null) return null;
  return Math.max(
    title ?? -Infinity,
    (prompt ?? -Infinity) * PROMPT_WEIGHT,
    (project ?? -Infinity) * PROJECT_WEIGHT,
  );
}

/** The place id of the General pseudo-project: threads that belong to no
 * project. Frontend only; the daemon never sees it (see createParams). */
export const GENERAL_ID = "@general";

/** General as a place beside the real projects: the same board, sidebar and tab. */
export const GENERAL_PROJECT = { id: GENERAL_ID, name: "General", path: "", threads: 0 } as const;

/** The place a thread lives in: General, its project, or none. */
export function placeOf(t: { projectId?: string; general?: boolean }): string | undefined {
  return t.general ? GENERAL_ID : t.projectId;
}

/** The thread.create params for a place. General has no project and no worktree. */
export function createParams(place: string): { general: true } | { projectId: string } {
  return place === GENERAL_ID ? { general: true } : { projectId: place };
}
