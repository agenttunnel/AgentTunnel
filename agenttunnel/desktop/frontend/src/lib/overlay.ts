// The launcher overlay's list: pure data, no React. Typing is a prompt as much
// as a search, so a non-empty query offers to start a thread with it first,
// then the threads it matches. An empty query shows the threads that want the
// user, most urgent first.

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
};

export type OverlayProject = { id: string; name: string };

type ThreadItem = { kind: "thread"; key: string; thread: OverlayThread; project?: OverlayProject; status: ThreadStatus };

export type OverlayItem = { kind: "new"; key: string; project: OverlayProject; prompt: string } | ThreadItem;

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

export function overlayItems(
  query: string,
  projects: OverlayProject[],
  threads: OverlayThread[],
  limit = OVERLAY_LIMIT,
): OverlayItem[] {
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
    return live
      .map(row)
      .sort((a, b) => URGENCY[a.status] - URGENCY[b.status])
      .slice(0, limit);
  }

  const preferred = preferredProject(threads, projects);
  const start = (p: OverlayProject): OverlayItem => ({ kind: "new", key: `new:${p.id}`, project: p, prompt });
  const matches = live
    .flatMap((t) => {
      const project = t.projectId ? byId.get(t.projectId) : undefined;
      const score = threadSearchScore(t, prompt, project?.name);
      return score === null ? [] : [{ item: row(t), score }];
    })
    .sort((a, b) => b.score - a.score)
    .map((m) => m.item);
  const others = projects.filter((p) => p !== preferred).map(start);
  return [...(preferred ? [start(preferred)] : []), ...matches, ...others].slice(0, limit);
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
