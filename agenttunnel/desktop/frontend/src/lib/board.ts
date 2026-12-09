// The thread's Tasks board: the agreed plan and the dispatched agents, as one
// set of cards. A plan task and the agent dispatched under the same name are
// one card, so the board never shows the same work twice. Pure: no React.

import type { TaskItem } from "./tasks";

/** The fields the board reads from a thread agent. */
export type BoardAgent = {
  id: string;
  name?: string;
  role: string;
  task: string;
  status: string;
  dependsOn?: string[];
};

export type BoardColumnId = "todo" | "doing" | "done" | "failed";

/** Columns in workflow order. Every card lands in exactly one column. */
export const BOARD_COLUMNS: { id: BoardColumnId; title: string }[] = [
  { id: "todo", title: "To do" },
  { id: "doing", title: "In progress" },
  { id: "done", title: "Done" },
  { id: "failed", title: "Failed" },
];

/** Maps an agent status to its board column. Unknown statuses count as to-do. */
export function boardColumn(status: string): BoardColumnId {
  switch (status) {
    case "running":
      return "doing";
    case "succeeded":
      return "done";
    case "failed":
    case "cancelled":
      return "failed";
    default:
      return "todo";
  }
}

/** A plan task's column, from the status the lead set on it. */
function taskColumn(status: string): BoardColumnId {
  switch (status) {
    case "doing":
      return "doing";
    case "done":
      return "done";
    default:
      return "todo";
  }
}

/**
 * One card. A plan task with a dispatched agent carries both: the agent's
 * status is the live one, and the plan supplies the title and dependencies.
 * A card with no agent is plan work nobody has dispatched yet.
 */
export type BoardCard = {
  key: string;
  name: string;
  title: string;
  column: BoardColumnId;
  agent: BoardAgent | null;
  task: TaskItem | null;
};

/**
 * Groups the plan and the dispatched work into board columns. Team leads are
 * excluded: the board shows the work, not the leads that dispatched it. A plan
 * task links to the latest non-lead agent with its name, as the scheduler
 * resolves names. An agent still pending counts as to-do, so a plan task the
 * lead already marked doing or done keeps that status until the agent starts.
 */
export function groupBoard<T extends BoardAgent>(
  agents: T[],
  tasks: readonly TaskItem[] | null | undefined,
): Record<BoardColumnId, BoardCard[]> {
  const out: Record<BoardColumnId, BoardCard[]> = { todo: [], doing: [], done: [], failed: [] };
  const work = agents.filter((a) => a.role !== "orchestrator");
  const byName = new Map<string, T>();
  for (const a of work) if (a.name) byName.set(a.name, a);
  const linked = new Set<T>();

  for (const t of tasks ?? []) {
    const a = byName.get(t.name) ?? null;
    if (a) linked.add(a);
    const column = a && boardColumn(a.status) !== "todo" ? boardColumn(a.status) : taskColumn(t.status);
    out[column].push({ key: `plan:${t.name}`, name: t.name, title: t.title, column, agent: a, task: t });
  }
  for (const a of work) {
    if (linked.has(a)) continue;
    const column = boardColumn(a.status);
    out[column].push({ key: a.id, name: a.name || a.id, title: a.task, column, agent: a, task: null });
  }
  return out;
}
