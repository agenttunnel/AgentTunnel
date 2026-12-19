// Stage artifacts: the wire shapes of the artifact ledger and the pure helpers the
// list and viewer use. Nothing here touches React or the wire.

export type ArtifactKind = "task" | "design" | "plan" | "implement" | "review" | "compare" | "decision";

export type ArtifactRuntime = { harness: string; model?: string; variant?: string };

export type ChangedFile = { path: string; added: number; removed: number };

export type ArtifactChanges = {
  branch?: string;
  head?: string;
  base?: string;
  files?: ChangedFile[];
  patchSha256: string;
  patchTruncated?: boolean;
};

export type Artifact = {
  id: string;
  ledger: string;
  seq: number;
  kind: ArtifactKind;
  /** The workflow node's key that produced it; empty for pipeline artifacts. */
  node?: string;
  title: string;
  revision: number;
  threadId: string;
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

export type LedgerVerify = { ok: boolean; problem?: string; head: string; records: number };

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

/** A run's artifacts, or a thread's. */
export type ArtifactScope = { runId: string } | { threadId: string };

export function scopeParams(scope: ArtifactScope): ArtifactScope {
  return "runId" in scope ? { runId: scope.runId } : { threadId: scope.threadId };
}

/** scopeKey names a scope for comparing two selections: a run and a thread never collide. */
export function scopeKey(scope: ArtifactScope): string {
  return "runId" in scope ? `run:${scope.runId}` : `thread:${scope.threadId}`;
}

export const KIND_LABEL: Record<ArtifactKind, string> = {
  task: "Task",
  design: "Design",
  plan: "Plan",
  implement: "Implement",
  review: "Review",
  compare: "Compare",
  decision: "Decision",
};

/** sortNewestFirst orders one node's artifacts by revision, newest first; within a revision, the latest record first. Returns a new array. */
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

export type VerifyState = { ok: boolean; label: string; problem: string };

/** verifyState turns the ledger's check into the badge: a verified ledger has no problem text. */
export function verifyState(verify: LedgerVerify): VerifyState {
  if (verify.ok) return { ok: true, label: "Verified", problem: "" };
  return { ok: false, label: "Not verified", problem: verify.problem || "The ledger did not verify." };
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
