// The design → plan → implement → review pipeline, read off the thread list.
// Each stage is an ordinary thread; `pipelineFrom` links a thread to the stage
// before it. Nothing here is stored: the chain is derived on every render from
// summaries the client already holds.

export type Mode = "design" | "plan" | "implement" | "review";
export const STAGES: Mode[] = ["design", "plan", "implement", "review"];

export type PipelineThread = {
  id: string;
  pipelineFrom?: string;
  mode?: Mode;
  designRuntime?: unknown;
  designers?: number;
  planRuntimes?: unknown[];
  interview?: boolean;
  archived?: boolean;
};

/** A thread's mode. Daemons that predate `mode` get it derived from the runtimes. */
export function modeOf(t: PipelineThread): Mode {
  return (
    t.mode ??
    (t.designRuntime ? "design" : t.planRuntimes?.length ? "plan" : t.interview ? "review" : "implement")
  );
}

/**
 * The pipeline the thread belongs to, as one thread per stage. It walks back
 * through `pipelineFrom` to the first stage, then forward from the thread
 * through the newest live thread that carries on from each stage.
 */
export function pipelineOf<T extends PipelineThread>(threads: T[], id: string): Partial<Record<Mode, T>> {
  const byId = new Map(threads.map((t) => [t.id, t]));
  // thread.list is newest first, so the first match is the newest: the same
  // thread the daemon hands the next stage's work to.
  const next = new Map<string, T>();
  for (const t of threads) {
    if (t.pipelineFrom && !t.archived && !next.has(t.pipelineFrom)) next.set(t.pipelineFrom, t);
  }
  const out: Partial<Record<Mode, T>> = {};
  const seen = new Set<string>();
  for (let t = byId.get(id); t && !seen.has(t.id); t = t.pipelineFrom ? byId.get(t.pipelineFrom) : undefined) {
    seen.add(t.id);
    out[modeOf(t)] ??= t;
  }
  for (let t = next.get(id); t && !seen.has(t.id); t = next.get(t.id)) {
    seen.add(t.id);
    out[modeOf(t)] ??= t;
  }
  return out;
}

/** The stages a thread in `s` hands its output on to. A design can become a plan or an implement. */
export function nextStages(s: Mode): Mode[] {
  switch (s) {
    case "design":
      return ["plan", "implement"];
    case "plan":
      return ["implement"];
    case "implement":
      return ["review"];
    case "review":
      return [];
  }
}
