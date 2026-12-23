// Pure tests for stage artifacts: ordering, grouping, formatting, and the read
// scheduler the list uses. Run with: bun test tests
import { expect, test } from "bun:test";
import {
  KIND_LABEL,
  artifactsForNode,
  changeTotals,
  isUnsupportedMethod,
  makeSingleFlight,
  receiversOf,
  runtimeLabel,
  scopeKey,
  scopeParams,
  shortHash,
  sortNewestFirst,
  sortScopeNewestFirst,
  verifyState,
  type Artifact,
  type Delivery,
} from "../src/lib/artifacts";

const art = (over: Partial<Artifact>): Artifact => ({
  id: "a1",
  ledger: "l1",
  seq: 1,
  kind: "plan",
  node: "plan",
  title: "Plan",
  revision: 1,
  threadId: "t1",
  turn: 1,
  author: "agent",
  bodyBytes: 10,
  createdAt: "2026-12-12T00:00:00Z",
  prevHash: "",
  hash: "abcdef0123456789",
  ...over,
});

const delivery = (seq: number, threadId: string, artifacts: string[]): Delivery => ({
  seq,
  threadId,
  artifacts,
  promptSha256: "p",
  createdAt: "2026-12-12T00:00:00Z",
  hash: "h",
});

test("newest revision first, then the latest record within a revision; input is not reordered", () => {
  const input = [
    art({ id: "old", revision: 1, seq: 9 }),
    art({ id: "r2-early", revision: 2, seq: 3 }),
    art({ id: "r2-late", revision: 2, seq: 7 }),
  ];
  expect(sortNewestFirst(input).map((a) => a.id)).toEqual(["r2-late", "r2-early", "old"]);
  expect(input[0].id).toBe("old");
});

test("a whole-scope list reads newest first by chain sequence, not per-node revision", () => {
  const input = [
    art({ id: "a-r2", node: "a", revision: 2, seq: 3 }),
    art({ id: "b-r1", node: "b", revision: 1, seq: 5 }),
  ];
  expect(sortScopeNewestFirst(input).map((a) => a.id)).toEqual(["b-r1", "a-r2"]);
  expect(sortNewestFirst(input).map((a) => a.id)).toEqual(["a-r2", "b-r1"]);
});

test("wire artifacts may omit node and changed files", () => {
  const bare: Artifact = {
    id: "b",
    ledger: "l1",
    seq: 2,
    kind: "plan",
    title: "Plan",
    revision: 1,
    threadId: "t1",
    turn: 1,
    author: "agent",
    bodyBytes: 1,
    createdAt: "2026-12-12T00:00:00Z",
    prevHash: "",
    hash: "h",
  };
  expect(artifactsForNode([bare], "plan")).toEqual([]);
  expect(changeTotals({ patchSha256: "x" })).toEqual({ files: 0, added: 0, removed: 0 });
});

test("a node's artifacts are its own, newest first", () => {
  const all = [
    art({ id: "p1", node: "plan", revision: 1 }),
    art({ id: "i1", node: "implement", revision: 1 }),
    art({ id: "p2", node: "plan", revision: 2 }),
  ];
  expect(artifactsForNode(all, "plan").map((a) => a.id)).toEqual(["p2", "p1"]);
  expect(artifactsForNode(all, "review")).toEqual([]);
});

test("receivers are the threads sent each artifact, in delivery order, without repeats", () => {
  const map = receiversOf([
    delivery(1, "impl", ["a"]),
    delivery(2, "review", ["a", "b"]),
    delivery(3, "impl", ["a"]),
  ]);
  expect(map.get("a")).toEqual(["impl", "review"]);
  expect(map.get("b")).toEqual(["review"]);
  expect(map.get("nobody")).toBeUndefined();
});

test("short hashes are eight characters", () => {
  expect(shortHash("0123456789abcdef")).toBe("01234567");
  expect(shortHash("abc")).toBe("abc");
});

test("runtime labels join harness, model and variant; a missing list is empty", () => {
  expect(
    runtimeLabel([
      { harness: "codex", model: "gpt-5", variant: "high" },
      { harness: "claude" },
    ]),
  ).toBe("codex · gpt-5 · high, claude");
  expect(runtimeLabel(undefined)).toBe("");
});

test("changed files sum to totals; no changes is zero", () => {
  expect(
    changeTotals({
      files: [
        { path: "a.go", added: 3, removed: 1 },
        { path: "b.go", added: 0, removed: 4 },
      ],
      patchSha256: "x",
    }),
  ).toEqual({ files: 2, added: 3, removed: 5 });
  expect(changeTotals(undefined)).toEqual({ files: 0, added: 0, removed: 0 });
});

test("a verified ledger has no problem text; an unverified one shows the problem", () => {
  expect(verifyState({ ok: true, head: "h", records: 4 })).toEqual({
    ok: true,
    tone: "ok",
    label: "Verified",
    problem: "",
    warning: "",
  });
  expect(verifyState({ ok: false, problem: "record 3 hash mismatch", head: "h", records: 4 })).toEqual({
    ok: false,
    tone: "bad",
    label: "Not verified",
    problem: "record 3 hash mismatch",
    warning: "",
  });
  expect(verifyState({ ok: false, head: "h", records: 0 }).problem).toBe("The ledger did not verify.");
});

test("a warning on a verified ledger is a warn tone, never a failure", () => {
  const state = verifyState({ ok: true, warning: "line 9: torn tail", head: "h", records: 4 });
  expect(state).toEqual({
    ok: true,
    tone: "warn",
    label: "Verified",
    problem: "",
    warning: "line 9: torn tail",
  });
  // A failed check keeps its problem and tone, and still carries any note.
  const failed = verifyState({ ok: false, problem: "seq 2, want 1", warning: "line 9: torn tail", head: "h", records: 1 });
  expect(failed.tone).toBe("bad");
  expect(failed.ok).toBe(false);
  expect(failed.warning).toBe("line 9: torn tail");
});

test("an agent artifact is labelled Agent", () => {
  expect(KIND_LABEL.agent).toBe("Agent");
});

test("only an unknown-method reply counts as an older daemon", () => {
  expect(isUnsupportedMethod('unknown method "artifact.list"')).toBe(true);
  expect(isUnsupportedMethod("Lost the connection to the daemon")).toBe(false);
});

test("a run and a thread with the same id are different scopes", () => {
  expect(scopeKey({ runId: "x" })).not.toBe(scopeKey({ threadId: "x" }));
  expect(scopeKey({ runId: "x" })).toBe(scopeKey({ runId: "x" }));
});

test("a subagent's scope is its thread's scope narrowed by agent id", () => {
  expect(scopeKey({ threadId: "t", agentId: "a" })).not.toBe(scopeKey({ threadId: "t" }));
  expect(scopeKey({ threadId: "t", agentId: "a" })).not.toBe(scopeKey({ threadId: "t", agentId: "b" }));
  expect(scopeKey({ threadId: "t" })).toBe(scopeKey({ threadId: "t" }));
  expect(scopeParams({ threadId: "t", agentId: "a" })).toEqual({ threadId: "t", agentId: "a" });
  expect(scopeParams({ threadId: "t" })).toEqual({ threadId: "t" });
  expect(scopeParams({ runId: "r" })).toEqual({ runId: "r" });
});

test("artifacts with no files or patch hash still total to zero", () => {
  const changes = { patchSha256: undefined, files: undefined };
  expect(changeTotals(changes)).toEqual({ files: 0, added: 0, removed: 0 });
});

// Lets the scheduler's settle callbacks run: a fixed number of microtask turns, no timers.
async function settle() {
  for (let i = 0; i < 10; i++) await Promise.resolve();
}

function gatedTask() {
  const starts: Array<() => void> = [];
  const task = () =>
    new Promise<void>((resolve) => {
      starts.push(resolve);
    });
  return { task, starts };
}

test("a request while idle starts a read at once", () => {
  const g = gatedTask();
  const f = makeSingleFlight(g.task);
  f.request();
  expect(g.starts.length).toBe(1);
});

test("requests during a read fold into exactly one trailing read", async () => {
  const g = gatedTask();
  const f = makeSingleFlight(g.task);
  f.request();
  f.request();
  f.request();
  expect(g.starts.length).toBe(1);

  g.starts[0]();
  await settle();
  expect(g.starts.length).toBe(2);

  g.starts[1]();
  await settle();
  expect(g.starts.length).toBe(2);
});

test("a request after the read settles starts a fresh read", async () => {
  const g = gatedTask();
  const f = makeSingleFlight(g.task);
  f.request();
  g.starts[0]();
  await settle();
  f.request();
  expect(g.starts.length).toBe(2);
});

test("cancelling drops the trailing read and ignores later requests", async () => {
  const g = gatedTask();
  const f = makeSingleFlight(g.task);
  f.request();
  f.request();
  f.cancel();
  g.starts[0]();
  await settle();
  f.request();
  expect(g.starts.length).toBe(1);
});

test("a failed read does not wedge the scheduler", async () => {
  const runs: Array<() => void> = [];
  const f = makeSingleFlight(
    () =>
      new Promise<void>((_, reject) => {
        runs.push(() => reject(new Error("daemon went away")));
      }),
  );
  f.request();
  runs[0]();
  await settle();
  f.request();
  expect(runs.length).toBe(2);
});
