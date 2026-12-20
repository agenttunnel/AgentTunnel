// Stage artifacts: the wire shapes of the artifact ledger and the pure helpers the
// list and viewer use. Nothing here touches React or the wire.

/** agent is a dispatched subagent's output; its node is the task name. */
export type ArtifactKind = "task" | "design" | "plan" | "implement" | "review" | "compare" | "decision" | "agent";

export type ArtifactRuntime = { harness: string; model?: string; variant?: string };

export type ChangedFile = { path: string; added: number; removed: number };

/** The daemon omits files and patchSha256 when they are empty. */
export type ArtifactChanges = {
  branch?: string;
  head?: string;
  base?: string;
  files?: ChangedFile[];
  patchSha256?: string;
  patchTruncated?: boolean;
};

export type Artifact = {
  id: string;
  ledger: string;
  seq: number;
  kind: ArtifactKind;
  /** The workflow node's key that produced it, when a workflow stage made it. */
  node?: string;
  title: string;
  revision: number;
  /** Always set: the thread the artifact belongs to. */
  threadId: string;
  /** The subagent that made it, when one did. */
  agentId?: string;
  role?: string;
  turn: number;
  author: "agent" | "user";
  runtimes?: ArtifactRuntime[];
  bodyBytes: number;
  bodyTruncated?: boolean;
  changes?: ArtifactChanges;
  verdict?: string;
  winner?: string;
  vars?: Record<string, string>;
  failed?: boolean;
  /** Artifact ids this one consumed. */
  inputs?: string[];
  createdAt: string;
  prevHash: string;
  hash: string;
};

/** A record that a thread received a set of artifacts as its prompt. */
export type Delivery = {
  seq: number;
  threadId: string;
  artifacts: string[];
  promptSha256: string;
  createdAt: string;
  hash: string;
};

/** warning is a note on a ledger that still verifies, such as a torn tail line from a crash. It is not a failure. */
export type LedgerVerify = { ok: boolean; problem?: string; warning?: string; head: string; records: number };

/** artifact.list: the ledger's artifacts and deliveries, plus whether its chain verifies. */
export type ArtifactListing = {
  ledger: string;
  artifacts: Artifact[];
  deliveries: Delivery[];
  verify: LedgerVerify;
};

/** artifact.get: one artifact with its body, and its patch when it changed files. */
export type ArtifactDetail = Omit<Artifact, "changes"> & {
  body: string;
  changes?: ArtifactChanges & { patch: string };
};

/** artifact.export: a named file, Markdown or HTML, for one artifact or the whole audit. */
export type ArtifactExport = { name: string; content: string };

/** A run's artifacts, or a thread's, or one subagent's within a thread. */
export type ArtifactScope = { runId: string } | { threadId: string; agentId?: string };

export function scopeParams(scope: ArtifactScope): Record<string, string> {
  if ("runId" in scope) return { runId: scope.runId };
  return scope.agentId ? { threadId: scope.threadId, agentId: scope.agentId } : { threadId: scope.threadId };
}

/** scopeKey names a scope for comparing two selections: a run, a thread and a subagent never collide. */
export function scopeKey(scope: ArtifactScope): string {
  if ("runId" in scope) return `run:${scope.runId}`;
  return scope.agentId ? `thread:${scope.threadId}/agent:${scope.agentId}` : `thread:${scope.threadId}`;
}

export const KIND_LABEL: Record<ArtifactKind, string> = {
  task: "Task",
  design: "Design",
  plan: "Plan",
  implement: "Implement",
  review: "Review",
  compare: "Compare",
  decision: "Decision",
  agent: "Agent",
};

/** sortNewestFirst orders by revision, newest first; within a revision, the latest record first. Returns a new array. */
export function sortNewestFirst(artifacts: Artifact[]): Artifact[] {
  return [...artifacts].sort((a, b) => b.revision - a.revision || b.seq - a.seq);
}

/** sortScopeNewestFirst orders a whole-scope list newest first by chain sequence, since revision is per node and thread. */
export function sortScopeNewestFirst(artifacts: Artifact[]): Artifact[] {
  return [...artifacts].sort((a, b) => b.seq - a.seq);
}

/** artifactsForNode is the newest-first artifacts one workflow node produced. */
export function artifactsForNode(artifacts: Artifact[], node: string): Artifact[] {
  return sortNewestFirst(artifacts.filter((a) => a.node === node));
}

/** receiversOf maps each artifact id to the threads that were sent it, in delivery order and without repeats. */
export function receiversOf(deliveries: Delivery[]): Map<string, string[]> {
  const out = new Map<string, string[]>();
  for (const d of deliveries) {
    for (const id of d.artifacts) {
      const threads = out.get(id) ?? [];
      if (!threads.includes(d.threadId)) threads.push(d.threadId);
      out.set(id, threads);
    }
  }
  return out;
}

/** shortHash is the first eight characters of a hash: enough to read by eye, the full hash stays in a title. */
export function shortHash(hash: string): string {
  return hash.slice(0, 8);
}

/** runtimeLabel reads the runtimes an artifact was made with, e.g. "codex · gpt-5 · high, claude". */
export function runtimeLabel(runtimes?: ArtifactRuntime[]): string {
  return (runtimes ?? [])
    .map((r) => [r.harness, r.model, r.variant].filter(Boolean).join(" · "))
    .filter(Boolean)
    .join(", ");
}

/** changeTotals sums an artifact's changed files. */
export function changeTotals(changes?: ArtifactChanges): { files: number; added: number; removed: number } {
  const files = changes?.files ?? [];
  return {
    files: files.length,
    added: files.reduce((n, f) => n + f.added, 0),
    removed: files.reduce((n, f) => n + f.removed, 0),
  };
}

/**
 * tone is the badge colour: "bad" is a failed check, "warn" a verified ledger with a
 * note (shown in its own colour, never as a failure), "ok" a clean verify.
 */
export type VerifyState = { ok: boolean; tone: "ok" | "warn" | "bad"; label: string; problem: string; warning: string };

/** verifyState turns the ledger's check into the badge: a verified ledger has no problem text. */
export function verifyState(verify: LedgerVerify): VerifyState {
  const warning = verify.warning ?? "";
  if (verify.ok) return { ok: true, tone: warning ? "warn" : "ok", label: "Verified", problem: "", warning };
  return {
    ok: false,
    tone: "bad",
    label: "Not verified",
    problem: verify.problem || "The ledger did not verify.",
    warning,
  };
}

/** isUnsupportedMethod is true when the daemon does not know the method: an older daemon, which should show nothing. */
export function isUnsupportedMethod(message: string): boolean {
  return /unknown method/i.test(message);
}

/**
 * makeSingleFlight runs task at most once at a time. A request that arrives while
 * a run is in flight queues exactly one trailing run; any further requests fold
 * into that one. cancel stops any trailing run, so a closed view never reads again.
 */
export type SingleFlight = { request: () => void; cancel: () => void };

export function makeSingleFlight(task: () => Promise<void>): SingleFlight {
  let busy = false;
  let queued = false;
  let cancelled = false;
  const run = () => {
    busy = true;
    queued = false;
    void task()
      .catch(() => undefined)
      .finally(() => {
        busy = false;
        if (queued && !cancelled) run();
      });
  };
  return {
    request() {
      if (cancelled) return;
      if (busy) queued = true;
      else run();
    },
    cancel() {
      cancelled = true;
    },
  };
}
