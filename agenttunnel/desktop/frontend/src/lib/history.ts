// Undo and redo for reversible changes (rename, archive, auto mode, peer
// messages). Each entry carries closures that issue the forward and inverse
// RPCs, so the stack knows nothing about threads or the wire. A step moves the
// entry before its RPC runs and moves it back if the RPC is refused, so a
// failed step leaves both stacks as they were. Steps are serialized.

import { useCallback, useRef, useState } from "react";
import { useLatestCallback } from "./store";
import { type Dir, type HistoryEntry, type Stacks, forgetThread, pushEntry, shift } from "./historyStack";

export type { HistoryEntry } from "./historyStack";

/** A reversible change made in another window (the Overlay palette). Its undo and
 * redo are plain RPC calls, so the main window replays them on its own connection. */
export type HistoryChange = {
  label: string;
  threadId: string;
  undo: { method: string; params: Record<string, unknown> };
  redo: { method: string; params: Record<string, unknown> };
};

export function useHistory({ onError, onApplied }: { onError: (message: string) => void; onApplied: () => void }) {
  const [stacks, setStacks] = useState<Stacks>({ undo: [], redo: [] });
  const ref = useRef(stacks);
  const reportError = useLatestCallback(onError);
  const applied = useLatestCallback(onApplied);

  const commit = useCallback((next: Stacks) => {
    ref.current = next;
    setStacks(next);
  }, []);

  const record = useCallback((entry: HistoryEntry) => commit(pushEntry(ref.current, entry)), [commit]);

  const forget = useCallback((threadId: string) => commit(forgetThread(ref.current, threadId)), [commit]);

  // Steps run one at a time, so quick repeated presses each take the next
  // entry rather than being dropped. A refused step cancels the ones queued
  // behind it, which would only hit the same entry again.
  const queue = useRef<Promise<void>>(Promise.resolve());
  const epoch = useRef(0);

  const step = useCallback(
    (dir: Dir) => {
      const queuedAt = epoch.current;
      const run = async () => {
        if (queuedAt !== epoch.current) return;
        const cur = ref.current;
        const entry = cur[dir][cur[dir].length - 1];
        if (!entry) return;
        commit(shift(cur, entry, dir));
        try {
          await entry[dir]();
          applied();
        } catch (e) {
          epoch.current++;
          commit(shift(ref.current, entry, dir === "undo" ? "redo" : "undo"));
          reportError(e instanceof Error ? e.message : String(e));
        }
      };
      queue.current = queue.current.then(run);
      return queue.current;
    },
    [commit, applied, reportError],
  );

  const undo = useCallback(() => step("undo"), [step]);
  const redo = useCallback(() => step("redo"), [step]);
  const top = (dir: Dir) => stacks[dir][stacks[dir].length - 1];

  return {
    canUndo: stacks.undo.length > 0,
    canRedo: stacks.redo.length > 0,
    undoLabel: top("undo")?.label ?? "",
    redoLabel: top("redo")?.label ?? "",
    record,
    forget,
    undo,
    redo,
  };
}
