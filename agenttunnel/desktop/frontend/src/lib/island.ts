// The status island's fold: pure data over the thread list, no React, no RPC.
// The island page keeps its own feed (like the overlay), and this module is
// what turns rows into the pill's phase and the drop-down's ordering.

import { watched, type AttentionThread } from "./watched";
import { threadStatus, type ThreadStatus } from "./threadStatus";

/** The thread.list fields the island reads. */
export type IslandThread = AttentionThread & {
  decisions?: number;
  reviewUrl?: string;
  waiting?: unknown;
  draft?: boolean;
  messages: number;
};

/** The pill's one honest phase: something wants the user, or work runs, or quiet. */
export type IslandPhase = "idle" | "working" | "needsyou";

export type IslandState = { phase: IslandPhase; needsYou: number; working: number };

/**
 * islandState folds the rows into the pill: needsYou counts watched threads
 * with a decision waiting (question, verdict or approval) or unseen output;
 * working counts watched threads with running agents. Needs-you outranks
 * working, so the pill never hides a question behind a spinner.
 */
export function islandState(threads: IslandThread[]): IslandState {
  let needsYou = 0;
  let working = 0;
  for (const t of threads) {
    if (!watched(t)) continue;
    const s = threadStatus(t);
    if (s === "deciding" || s === "asking" || s === "unseen") needsYou++;
    if ((t.runningAgents ?? 0) > 0) working++;
  }
  const phase: IslandPhase = needsYou > 0 ? "needsyou" : working > 0 ? "working" : "idle";
  return { phase, needsYou, working };
}

/** Most urgent first, mirroring the launcher's order: what wants the user
 * leads, then what finished since they last looked, then what is running. */
const URGENCY: Record<ThreadStatus, number> = {
  deciding: 0,
  asking: 0,
  unseen: 1,
  running: 2,
  scheduled: 3,
  draft: 4,
  new: 4,
  idle: 4,
};

/**
 * islandRows is the drop-down list: watched threads that are alive for the
 * user — something to answer, something unread, or work in progress — most
 * urgent first. Quiet threads stay out; the list is what wants you, not the
 * whole board. Array.sort is stable, so equal urgency keeps the daemon's
 * newest-first order.
 */
export function islandRows(threads: IslandThread[]): IslandThread[] {
  return threads
    .filter((t) => watched(t) && alive(threadStatus(t)))
    .sort((a, b) => URGENCY[threadStatus(a)] - URGENCY[threadStatus(b)]);
}

const ALIVE: ReadonlySet<ThreadStatus> = new Set(["deciding", "asking", "unseen", "running"]);

/** alive is whether a thread still belongs on the island's list. */
function alive(s: ThreadStatus): boolean {
  return ALIVE.has(s);
}

/**
 * approvalWaiting derives the PR leg on the client: whatever decisions are
 * left after the question leg (pendingQuestions) and the verdict leg (a
 * review thread with unread output) is a forge review decision, so a row can
 * say why it wants the user even though the daemon folds the legs into one
 * count.
 */
export function approvalWaiting(t: IslandThread): boolean {
  const questions = t.pendingQuestions ?? 0;
  const verdict = t.reviewUrl && (t.unseen ?? false) ? 1 : 0;
  return (t.decisions ?? 0) - questions - verdict > 0;
}
