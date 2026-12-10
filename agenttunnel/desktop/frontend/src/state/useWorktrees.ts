import { useCallback, useRef, useState, type Dispatch, type SetStateAction } from "react";
import type { Rpc } from "../lib/rpc";
import type { Project } from "../lib/appTypes";
import type { ThreadState as BoardThreadState } from "../components/ThreadBoard";
import { mergeThreadStates } from "../lib/merge";
import { saveWorktreeScanAt } from "../lib/persisted";
import { pruneReady, worktreeRows, type WorktreeInfo, type WorktreeRow } from "../lib/worktrees";
import {
  WORKTREE_PROJECT_BATCH,
  WORKTREE_SCAN_RETRY_MS,
  WORKTREE_SCAN_TIMEOUT_MS,
} from "../lib/appConstants";

/** Worktrees for the Worktrees page and the daily prune check: per-project git facts, the batched loads, the actions, and the scan. */
export function useWorktrees({
  rpcRef,
  projects,
  setThreadStates,
}: {
  rpcRef: { readonly current: Rpc | null };
  projects: Project[];
  setThreadStates: Dispatch<SetStateAction<Record<string, BoardThreadState>>>;
}) {
  // Worktrees: per project, live git facts from worktree.list. They own the
  // global Worktrees page; loaded on demand and after each action, never on a
  // timer, because every refresh runs git in each worktree.
  const [worktrees, setWorktrees] = useState<Record<string, WorktreeInfo[] | undefined>>({});
  const [worktreesLoading, setWorktreesLoading] = useState(false);
  const [worktreesError, setWorktreesError] = useState<string | null>(null);
  // The daily scan's answer, shown as a prompt rather than removed silently.
  const [prunePrompt, setPrunePrompt] = useState<{
    candidates: WorktreeRow[];
    dirtyCount: number;
  } | null>(null);
  const scanningWorktrees = useRef(false);
  // Checkouts a background prune is removing now, so a second click does not
  // aim at paths already on their way out.
  const pruningPaths = useRef(new Set<string>());

  // --- worktree panel actions --------------------------------------------

  /** Loads the worktrees of the given projects. Each batch lands as it finishes,
   * so the page fills in instead of waiting on every project; a failing project
   * does not hide the others, and the first failure is reported once. It returns
   * what it loaded so a caller (the daily scan) can act without waiting for
   * React state to settle. */
  const loadWorktrees = useCallback(async (ids: string[]) => {
    const rpc = rpcRef.current;
    const loaded: Record<string, WorktreeInfo[]> = {};
    if (!rpc) return loaded;
    setWorktreesLoading(true);
    setWorktreesError(null);
    let failure: string | null = null;
    // Projects load in small batches: each list runs git in every one of its
    // worktrees, and the environment-wide page can have many projects.
    for (let i = 0; i < ids.length; i += WORKTREE_PROJECT_BATCH) {
      const batch = ids.slice(i, i + WORKTREE_PROJECT_BATCH);
      const results = await Promise.allSettled(
        batch.map((id) => rpc.call<WorktreeInfo[]>("worktree.list", { projectId: id })),
      );
      results.forEach((r, j) => {
        if (r.status === "fulfilled") loaded[batch[j]] = r.value;
      });
      setWorktrees((prev) => {
        const next = { ...prev };
        for (const [id, list] of Object.entries(loaded)) next[id] = list;
        return next;
      });
      const failed = results.find((r): r is PromiseRejectedResult => r.status === "rejected");
      if (failed && !failure) {
        failure = failed.reason instanceof Error ? failed.reason.message : String(failed.reason);
      }
    }
    if (failure) setWorktreesError(failure);
    setWorktreesLoading(false);
    return loaded;
  }, []);

  /** Runs one worktree mutation, then reloads that project's list. A refused
   * remove (dirty tree) shows the daemon's reason instead of failing silently. */
  const worktreeAction = async (projectId: string, method: string, params: Record<string, unknown>) => {
    const rpc = rpcRef.current;
    if (!rpc) return;
    let failure: string | null = null;
    try {
      await rpc.call(method, { projectId, ...params });
    } catch (e) {
      failure = e instanceof Error ? e.message : String(e);
    }
    await loadWorktrees([projectId]);
    if (failure) setWorktreesError(failure);
  };

  /** Removes merged, clean checkouts in the background. The caller does not
   * wait: removals run one at a time, then each affected project reloads once.
   * A failure (usually a running turn in that checkout) lands on the worktrees
   * error line. Dirty worktrees never reach here: they need the per-card discard
   * confirmation, and the daemon refuses them unforced. */
  const pruneMergedWorktrees = (targets: { projectId: string; path: string }[]) => {
    const rpc = rpcRef.current;
    const fresh = targets.filter((t) => !pruningPaths.current.has(t.path));
    if (!rpc || fresh.length === 0) return;
    for (const t of fresh) pruningPaths.current.add(t.path);
    void (async () => {
      let failure: string | null = null;
      try {
        for (const target of fresh) {
          try {
            await rpc.call("worktree.remove", { projectId: target.projectId, path: target.path, force: false });
          } catch (e) {
            if (!failure) failure = e instanceof Error ? e.message : String(e);
          } finally {
            pruningPaths.current.delete(target.path);
          }
        }
        await loadWorktrees([...new Set(fresh.map((t) => t.projectId))]);
        if (failure) setWorktreesError(failure);
      } catch {
        // loadWorktrees reports its own failures; the next refresh shows the state.
      }
    })();
  };

  /** The once-a-day background pass behind the prune prompt. It reads every
   * project's worktrees, asks the daemon for each owner's cached PR state, and
   * waits for the first forge answer so a cold cache does not look like "no
   * PRs". Nothing is removed here: the prompt asks first. */
  const scanWorktrees = useCallback(async () => {
    const rpc = rpcRef.current;
    if (!rpc || projects.length === 0 || scanningWorktrees.current) return;
    scanningWorktrees.current = true;
    try {
      const loaded = await loadWorktrees(projects.map((p) => p.id));
      if (Object.keys(loaded).length === 0) return;
      const ids = [
        ...new Set(
          Object.values(loaded)
            .flatMap((list) => list ?? [])
            .flatMap((w) => w.threadIds),
        ),
      ];
      let states: Record<string, BoardThreadState> = {};
      let forgeAnswered = ids.length === 0;
      if (ids.length > 0) {
        const deadline = Date.now() + WORKTREE_SCAN_TIMEOUT_MS;
        for (;;) {
          states = await rpc.call<Record<string, BoardThreadState>>("pr.states", { threadIds: ids });
          setThreadStates((prev) => mergeThreadStates(prev, states));
          const waiting = ids.some((id) => states[id] && !states[id].prKnown);
          if (!waiting) {
            forgeAnswered = true;
            break;
          }
          if (Date.now() >= deadline) break;
          await new Promise((resolve) => window.setTimeout(resolve, WORKTREE_SCAN_RETRY_MS));
        }
      }
      // A cold or slow forge is not "no merged PRs": leave the day unmarked so
      // the next background check asks again.
      if (!forgeAnswered) return;
      const rows = worktreeRows(projects, loaded, states);
      const candidates = pruneReady(rows);
      const dirtyCount = rows.filter((r) => r.tone === "merged-dirty").length;
      saveWorktreeScanAt(Date.now());
      if (candidates.length > 0) {
        setPrunePrompt({ candidates, dirtyCount });
      }
    } catch {
      // A scan is opportunistic: the page still polls PRs while it is open, and
      // the next daily check retries.
    } finally {
      scanningWorktrees.current = false;
    }
  }, [projects, loadWorktrees]);

  const pruneFromPrompt = () => {
    if (!prunePrompt) return;
    pruneMergedWorktrees(
      prunePrompt.candidates.map(({ project, worktree }) => ({
        projectId: project.id,
        path: worktree.path,
      })),
    );
    setPrunePrompt(null);
  };
  return {
    worktrees,
    worktreesLoading,
    worktreesError,
    prunePrompt,
    setPrunePrompt,
    scanningWorktrees,
    loadWorktrees,
    worktreeAction,
    pruneMergedWorktrees,
    pruneFromPrompt,
    scanWorktrees,
  };
}
