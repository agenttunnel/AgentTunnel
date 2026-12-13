// The island fold: counts, phase transitions, urgency order and the watched
// filter, all pure over thread.list rows.
import { expect, test } from "bun:test";
import { approvalWaiting, islandRows, islandState, type IslandThread } from "../src/lib/island";

const row = (o: Partial<IslandThread>): IslandThread => ({ id: "t", title: "T", messages: 3, ...o });

test("needs-you outranks working; empty is idle; running alone is working", () => {
  expect(islandState([]).phase).toBe("idle");
  expect(islandState([row({ runningAgents: 2 })]).phase).toBe("working");
  const s = islandState([row({ runningAgents: 2, decisions: 1 }), row({ runningAgents: 1 })]);
  expect(s.phase).toBe("needsyou");
  expect(s.needsYou).toBe(1);
  expect(s.working).toBe(2);
});

test("needsYou counts deciding, asking and unseen rows", () => {
  const threads = [
    row({ id: "a", decisions: 1 }),
    row({ id: "b", pendingQuestions: 1 }),
    row({ id: "c", unseen: true }),
    row({ id: "d", runningAgents: 3 }),
  ];
  const s = islandState(threads);
  expect(s.needsYou).toBe(3);
  expect(s.working).toBe(1);
});

test("archived and orchestrator-owned threads never count", () => {
  const s = islandState([
    row({ id: "a", archived: true, decisions: 2, runningAgents: 1 }),
    row({ id: "b", owner: "orchestrator", decisions: 1 }),
  ]);
  expect(s).toEqual({ phase: "idle", needsYou: 0, working: 0 });
  expect(
    islandRows([row({ id: "a", archived: true, decisions: 1 }), row({ id: "b", runningAgents: 1 })]),
  ).toHaveLength(1);
});

test("islandRows orders most urgent first and keeps the feed order within a tier", () => {
  const rows = [
    row({ id: "running", runningAgents: 1 }),
    row({ id: "unseen", unseen: true }),
    row({ id: "asking", pendingQuestions: 1 }),
    row({ id: "deciding", decisions: 1 }),
  ];
  // asking and deciding share the needs-you tier, so their feed order holds.
  expect(islandRows(rows).map((t) => t.id)).toEqual(["asking", "deciding", "unseen", "running"]);
});

test("islandRows drops threads with nothing alive: idle, draft, scheduled", () => {
  const rows = [
    row({ id: "idle", messages: 5 }),
    row({ id: "draft", draft: true }),
    row({ id: "wat", waiting: { dependsOn: [] } }),
    row({ id: "live", runningAgents: 1 }),
  ];
  expect(islandRows(rows).map((t) => t.id)).toEqual(["live"]);
});

test("approvalWaiting is what decisions remain after the question and verdict legs", () => {
  expect(approvalWaiting(row({ decisions: 1 }))).toBe(true);
  expect(approvalWaiting(row({ decisions: 2, pendingQuestions: 1 }))).toBe(true);
  expect(approvalWaiting(row({ decisions: 1, pendingQuestions: 1 }))).toBe(false);
  expect(approvalWaiting(row({ decisions: 1, reviewUrl: "https://x/pull/1", unseen: true }))).toBe(false);
  expect(approvalWaiting(row({ decisions: 0 }))).toBe(false);
  // No decisions field (an approvals:false caller): never an approval.
  expect(approvalWaiting(row({ pendingQuestions: 1 }))).toBe(false);
});
