// What the Home page reports comes straight from the thread list.
import { expect, test } from "bun:test";
import type { ThreadSummary } from "../src/App";
import { greeting, homeInsights } from "../src/lib/home";

const NOW = Date.parse("2026-12-09T12:00:00Z");
const ago = (days: number) => new Date(NOW - days * 86_400_000).toISOString();
const thread = (id: string, extra: Partial<ThreadSummary> = {}): ThreadSummary => ({
  id,
  title: id,
  messages: 2,
  agents: 1,
  autoMode: false,
  projectId: "p1",
  updatedAt: ago(1),
  ...extra,
});

test("threads needing you, running and unseen are split out of recents", () => {
  const out = homeInsights(
    [
      thread("ask", { pendingQuestions: 1 }),
      thread("run", { runningAgents: 1 }),
      thread("seen", { unseen: true }),
      thread("old", { updatedAt: ago(2) }),
    ],
    NOW,
  );
  expect(out.needsYou.map((t) => t.id)).toEqual(["ask"]);
  expect(out.running.map((t) => t.id)).toEqual(["run"]);
  expect(out.unseen.map((t) => t.id)).toEqual(["seen"]);
  expect(out.recent.map((t) => t.id)).toEqual(["old"]);
});

test("drafts, empty threads and archived threads are not offered to pick up", () => {
  const out = homeInsights(
    [thread("draft", { draft: true }), thread("empty", { messages: 0 }), thread("gone", { archived: true })],
    NOW,
  );
  expect(out.recent).toEqual([]);
  expect(out.activeThisWeek).toBe(2);
});

test("the busiest place is the one with the most threads touched this week", () => {
  const out = homeInsights(
    [thread("a", { projectId: "p1" }), thread("b", { projectId: "p2" }), thread("c", { projectId: "p2" }), thread("d", { projectId: "p1", updatedAt: ago(20) })],
    NOW,
  );
  expect(out.busiest).toEqual({ place: "p2", threads: 2 });
  expect(out.activeThisWeek).toBe(3);
});

test("general threads count under General, and no activity means no busiest place", () => {
  expect(homeInsights([thread("g", { projectId: undefined, general: true })], NOW).busiest?.place).toBe("@general");
  expect(homeInsights([thread("a", { updatedAt: ago(40) })], NOW).busiest).toBeNull();
});

test("dormant counts month-old idle threads; stale counts only running ones", () => {
  const out = homeInsights(
    [
      thread("idle", { updatedAt: ago(45) }),
      thread("busy-old", { updatedAt: ago(45), runningAgents: 1, stale: true }),
      thread("fine", { runningAgents: 1 }),
    ],
    NOW,
  );
  expect(out.dormant).toBe(1);
  expect(out.stale).toBe(1);
});

test("greeting follows the hour", () => {
  expect([2, 9, 14, 20].map(greeting)).toEqual(["Working late", "Good morning", "Good afternoon", "Good evening"]);
});
