// The plan → build → review pipeline, read off the thread list. Each stage is
// an ordinary thread; `pipelineFrom` links a thread to the stage before it.
// Nothing here is stored: the chain is derived on every render from summaries
// the client already holds.

export type Stage = "plan" | "build" | "review";
export const STAGES: Stage[] = ["plan", "build", "review"];

export type PipelineThread = {
  id: string;
  pipelineFrom?: string;
  stage?: Stage;
  planRuntimes?: unknown[];
  archived?: boolean;
};

/** A thread's stage. Daemons that predate `stage` get it derived from the plan panel. */
export function stageOf(t: PipelineThread): Stage {
  return t.stage ?? (t.planRuntimes?.length ? "plan" : "build");
}

/**
 * The pipeline the thread belongs to, as one thread per stage. It walks back
 * through `pipelineFrom` to the first stage, then forward from the thread
 * through the newest live thread that carries on from each stage.
 */
export function pipelineOf<T extends PipelineThread>(threads: T[], id: string): Partial<Record<Stage, T>> {
  const byId = new Map(threads.map((t) => [t.id, t]));
  // thread.list is newest first, so the first match is the newest: the same
  // thread the daemon hands the next stage's work to.
  const next = new Map<string, T>();
  for (const t of threads) {
    if (t.pipelineFrom && !t.archived && !next.has(t.pipelineFrom)) next.set(t.pipelineFrom, t);
  }
  const out: Partial<Record<Stage, T>> = {};
  const seen = new Set<string>();
  for (let t = byId.get(id); t && !seen.has(t.id); t = t.pipelineFrom ? byId.get(t.pipelineFrom) : undefined) {
    seen.add(t.id);
    out[stageOf(t)] ??= t;
  }
  for (let t = next.get(id); t && !seen.has(t.id); t = next.get(t.id)) {
    seen.add(t.id);
    out[stageOf(t)] ??= t;
  }
  return out;
}

/** The stage after this one, or null for the last. */
export function nextStage(s: Stage): Stage | null {
  return STAGES[STAGES.indexOf(s) + 1] ?? null;
}
