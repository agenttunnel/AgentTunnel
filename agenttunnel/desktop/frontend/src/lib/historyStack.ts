// The pure part of undo and redo: which entries sit on which stack. No React
// and no wire, so it can be tested on its own.

export type HistoryEntry = {
  /** What the change was, e.g. "rename" or "auto mode on". */
  label: string;
  /** The threads the change touched. Deleting one drops the entry, since its
   * undo and redo could only fail once that thread is gone. */
  threadIds?: readonly string[];
  /** Reverts the change. Rejects when the daemon refuses the call. */
  undo: () => Promise<void>;
  /** Applies the change again. */
  redo: () => Promise<void>;
};

export type Dir = "undo" | "redo";
export type Stacks = Record<Dir, HistoryEntry[]>;

/** Oldest changes fall off first. */
export const HISTORY_LIMIT = 50;

/** A new change ends the redo branch, as in an editor. */
export function pushEntry(s: Stacks, entry: HistoryEntry): Stacks {
  return { undo: [...s.undo, entry].slice(-HISTORY_LIMIT), redo: [] };
}

/** Drops every entry, on either side, that touched a deleted thread. */
export function forgetThread(s: Stacks, threadId: string): Stacks {
  const keep = (e: HistoryEntry) => !e.threadIds?.includes(threadId);
  return { undo: s.undo.filter(keep), redo: s.redo.filter(keep) };
}

/** Moves an entry from one stack to the other, by identity. */
export function shift(s: Stacks, entry: HistoryEntry, from: Dir): Stacks {
  const to: Dir = from === "undo" ? "redo" : "undo";
  return { ...s, [from]: s[from].filter((e) => e !== entry), [to]: [...s[to], entry] };
}
