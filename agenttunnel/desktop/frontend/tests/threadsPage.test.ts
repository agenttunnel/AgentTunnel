// The all-threads page lists running threads apart from the rest.
import { expect, test } from "bun:test";
import type { ThreadSummary } from "../src/App";
import { splitRunning } from "../src/components/ThreadsPage";

const thread = (id: string, extra: Partial<ThreadSummary> = {}): ThreadSummary => ({
  id,
  title: id,
  messages: 1,
  agents: 1,
  autoMode: false,
  projectId: "p1",
  updatedAt: "2026-12-09T12:00:00Z",
  ...extra,
});

test("threads with live agents are split from the rest", () => {
  const out = splitRunning([
    thread("idle"),
    thread("busy", { runningAgents: 2 }),
    thread("asking", { pendingQuestions: 1 }),
  ]);
  expect(out.running.map((t) => t.id)).toEqual(["busy"]);
  expect(out.rest.map((t) => t.id)).toEqual(["idle", "asking"]);
});

test("archived threads stay out of both lists", () => {
  const out = splitRunning([thread("gone", { archived: true, runningAgents: 1 }), thread("kept")]);
  expect(out.running).toEqual([]);
  expect(out.rest.map((t) => t.id)).toEqual(["kept"]);
});

test("each side sorts newest first", () => {
  const out = splitRunning([
    thread("old", { updatedAt: "2026-12-01T00:00:00Z" }),
    thread("new", { updatedAt: "2026-12-08T00:00:00Z" }),
    thread("live-old", { runningAgents: 1, updatedAt: "2026-12-02T00:00:00Z" }),
    thread("live-new", { runningAgents: 1, updatedAt: "2026-12-07T00:00:00Z" }),
  ]);
  expect(out.rest.map((t) => t.id)).toEqual(["new", "old"]);
  expect(out.running.map((t) => t.id)).toEqual(["live-new", "live-old"]);
});

test("a search keeps the ranking it was given", () => {
  const ranked = [thread("second", { updatedAt: "2026-12-01T00:00:00Z" }), thread("first", { updatedAt: "2026-12-08T00:00:00Z" })];
  expect(splitRunning(ranked, true).rest.map((t) => t.id)).toEqual(["second", "first"]);
});

test("a thread whose workflow run is in flight is a running row", () => {
  const runsById = new Map([
    ["run-1", { id: "run-1", workflowId: "wf", def: { name: "x", nodes: [], edges: [] }, task: "", status: "active", nodes: {}, startedAt: "" }],
  ]);
  const runOf = (t: ThreadSummary) => t.workflowRun ? runsById.get(t.workflowRun) : undefined;
  const out = splitRunning(
    [thread("wf", { workflowRun: "run-1" }), thread("idle"), thread("old-run", { workflowRun: "run-gone" })],
    false,
    runOf,
  );
  expect(out.running.map((t) => t.id)).toEqual(["wf"]);
  expect(out.rest.map((t) => t.id)).toEqual(["idle", "old-run"]);
});
