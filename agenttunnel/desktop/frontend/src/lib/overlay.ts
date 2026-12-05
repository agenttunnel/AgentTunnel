// The launcher overlay's list: pure data, no React. Typing is a prompt as much
// as a search, so a non-empty query offers to start a thread with it, then the
// threads it matches. An empty query shows every live thread, most urgent
// first: what wants the user leads, then what finished since they last looked,
// then what is still running.

import { threadSearchScore } from "./threads";
import { threadStatus, type ThreadStatus } from "./threadStatus";

/** The thread.list fields the launcher reads. */
export type OverlayThread = {
  id: string;
  title: string;
  projectId?: string;
  firstPrompt?: string;
  archived?: boolean;
  messages: number;
  runningAgents?: number;
  pendingQuestions?: number;
  waiting?: unknown;
  unseen?: boolean;
  draft?: boolean;
  updatedAt?: string;
  agents?: number;
  parentThreadId?: string;
  worktree?: { path?: string; branch?: string } | null;
};

export type OverlayProject = { id: string; name: string; path?: string };

export type ThreadItem = {
  kind: "thread";
  key: string;
  thread: OverlayThread;
  project?: OverlayProject;
  status: ThreadStatus;
};

export type OverlayItem = { kind: "new"; key: string; project: OverlayProject; prompt: string } | ThreadItem;

/** A titled run of rows. An untitled section is the plain list. */
export type OverlaySection = { key: string; title?: string; items: OverlayItem[] };

/** How many rows the launcher shows; the rest are one more keystroke away. */
export const OVERLAY_LIMIT = 40;

const URGENCY: Record<ThreadStatus, number> = {
  asking: 0,
  unseen: 1,
  running: 2,
  scheduled: 3,
  draft: 4,
  new: 4,
  idle: 4,
};

/**
 * The project a new prompt lands in: the one the newest thread belongs to
 * (thread.list is newest first), else the first project.
 */
export function preferredProject(threads: OverlayThread[], projects: OverlayProject[]): OverlayProject | undefined {
  const byId = new Map(projects.map((p) => [p.id, p]));
  for (const t of threads) {
    const p = t.projectId ? byId.get(t.projectId) : undefined;
    if (p && !t.archived) return p;
  }
  return projects[0];
}

/**
 * The launcher's rows, grouped for rendering. An empty query is one untitled
 * section of live threads. A query leads with the "start a thread" rows (the
 * preferred project first, then every other project) and follows with the
 * threads it matches, best match first.
 */
export function overlaySections(
  query: string,
  projects: OverlayProject[],
  threads: OverlayThread[],
  limit = OVERLAY_LIMIT,
): OverlaySection[] {
  const byId = new Map(projects.map((p) => [p.id, p]));
  const row = (t: OverlayThread): ThreadItem => ({
    kind: "thread",
    key: `thread:${t.id}`,
    thread: t,
    project: t.projectId ? byId.get(t.projectId) : undefined,
    status: threadStatus(t),
  });
  const live = threads.filter((t) => !t.archived);
  const prompt = query.trim();

  if (prompt === "") {
    // Array.sort is stable, so equal urgency keeps the daemon's newest-first order.
    const items = live
      .map(row)
      .sort((a, b) => URGENCY[a.status] - URGENCY[b.status])
      .slice(0, limit);
    return items.length > 0 ? [{ key: "threads", items }] : [];
  }

  const preferred = preferredProject(threads, projects);
  const start = (p: OverlayProject): OverlayItem => ({ kind: "new", key: `new:${p.id}`, project: p, prompt });
  const starts = [...(preferred ? [preferred] : []), ...projects.filter((p) => p !== preferred)].map(start);
  const matches = live
    .flatMap((t) => {
      const project = t.projectId ? byId.get(t.projectId) : undefined;
      const score = threadSearchScore(t, prompt, project?.name);
      return score === null ? [] : [{ item: row(t), score }];
    })
    .sort((a, b) => b.score - a.score)
    .map((m) => m.item);

  const sections: OverlaySection[] = [];
  let left = limit;
  if (starts.length > 0 && left > 0) {
    const items = starts.slice(0, left);
    left -= items.length;
    sections.push({ key: "start", title: "Start a thread", items });
  }
  if (matches.length > 0 && left > 0) {
    sections.push({ key: "matches", title: "Threads", items: matches.slice(0, left) });
  }
  return sections;
}

/** The rows in the order they are drawn, for keyboard selection. */
export function overlayItems(sections: OverlaySection[]): OverlayItem[] {
  return sections.flatMap((s) => s.items);
}

/** The newest reply from the thread's lead, for the launcher's thread view. */
export function lastReply(messages: { author: string; text: string }[] | null | undefined): string | undefined {
  if (!messages) return undefined;
  for (let i = messages.length - 1; i >= 0; i--) {
    const m = messages[i];
    if (m.author === "orchestrator" || m.author === "solo") return m.text;
  }
  return undefined;
}

/** The launcher's progress readout for one thread: the plan checklist and the
 * agent roster, both from the list row until thread.get lands. */
export type OverlayProgress = {
  tasksDone: number;
  tasksTotal: number;
  agentsRunning: number;
  agentsDone: number;
  agentsFailed: number;
  agentsTotal: number;
};

type ProgressAgent = { status?: string };

export function overlayProgress(
  row: Pick<OverlayThread, "runningAgents" | "agents"> | undefined,
  detail: {
    tasks?: { status?: string }[] | null;
    agents?: Record<string, ProgressAgent> | null;
  } | null | undefined,
): OverlayProgress {
  const tasks = detail?.tasks ?? [];
  const agents = detail?.agents ? Object.values(detail.agents) : [];
  let running = 0;
  let done = 0;
  let failed = 0;
  for (const a of agents) {
    if (a.status === "running") running++;
    else if (a.status === "succeeded") done++;
    else if (a.status === "failed" || a.status === "cancelled") failed++;
  }
  return {
    tasksDone: tasks.filter((x) => x.status === "done").length,
    tasksTotal: tasks.length,
    // The list row counts pending and running agents, so it is the honest
    // live number until the detail lands.
    agentsRunning: detail ? running : (row?.runningAgents ?? 0),
    agentsDone: done,
    agentsFailed: failed,
    agentsTotal: detail ? agents.length : (row?.agents ?? 0),
  };
}

/** The status counts the head shows, so the user sees what wants them before
 * reading a single row. */
export function overlayCounts(items: { status: ThreadStatus }[]): { asking: number; running: number; unseen: number } {
  let asking = 0;
  let running = 0;
  let unseen = 0;
  for (const i of items) {
    if (i.status === "asking") asking++;
    else if (i.status === "running") running++;
    else if (i.status === "unseen") unseen++;
  }
  return { asking, running, unseen };
}
