// The thread rows the user drives, and the filter that picks them out of
// thread.list. Kept in a leaf module with no imports, so pure folds (the
// attention signal, the status island) can share one definition without
// pulling in the RPC or React halves of their consumers.

/** The thread.list fields the attention signal and the island read. */
export type AttentionThread = {
  id: string;
  title: string;
  archived?: boolean;
  owner?: string;
  unseen?: boolean;
  pendingQuestions?: number;
  runningAgents?: number;
};

/** Threads the user drives; orchestrator-started subthreads report to their lead instead. */
export function watched(t: AttentionThread): boolean {
  return !t.archived && t.owner !== "orchestrator";
}
