// One honest status per thread, derived from the list row the daemon already
// sends. The sidebar, the breadcrumb and the palette all read it, so a thread
// never says "working" in one place and "idle" in another.

export type ThreadStatus = "deciding" | "running" | "asking" | "scheduled" | "unseen" | "draft" | "new" | "idle";

type StatusFields = {
  runningAgents?: number;
  pendingQuestions?: number;
  decisions?: number;
  waiting?: unknown;
  unseen?: boolean;
  draft?: boolean;
  messages: number;
};

/** Most urgent first: something waiting on the human outranks a running turn. */
export function threadStatus(t: StatusFields): ThreadStatus {
  // decisions folds questions, verdicts and approvals into one count; rows
  // from a daemon without the field (or nothing waiting) still read asking.
  if ((t.decisions ?? 0) > 0) return "deciding";
  if ((t.pendingQuestions ?? 0) > 0) return "asking";
  if ((t.runningAgents ?? 0) > 0) return "running";
  if (t.waiting) return "scheduled";
  if (t.unseen) return "unseen";
  if (t.draft) return "draft";
  if (t.messages === 0) return "new";
  return "idle";
}

/** isWorking: an agent runs in a thread the user drives, not an orchestrator's subthread. */
export function isWorking(threads: { runningAgents?: number; archived?: boolean; owner?: string }[]): boolean {
  return threads.some((t) => !t.archived && t.owner !== "orchestrator" && (t.runningAgents ?? 0) > 0);
}

/** The short label a status pill shows; idle and new threads show none. */
export const STATUS_LABEL: Record<ThreadStatus, string> = {
  deciding: "Needs you",
  asking: "Needs you",
  running: "Working",
  scheduled: "Scheduled",
  unseen: "Done",
  draft: "Draft",
  new: "",
  idle: "",
};

/** Statuses that ask for the user's eyes: the row is marked and counted. */
export function needsAttention(s: ThreadStatus): boolean {
  return s === "deciding" || s === "asking" || s === "unseen";
}
