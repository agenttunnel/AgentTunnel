// The all-threads view starts a new thread in the project the user is working in,
// and groups threads by the one honest status.
import { expect, test } from "bun:test";
import type { Project, ThreadSummary } from "../src/App";
import { defaultNewThreadProject, groupSuperThreads } from "../src/components/SuperView";

const projects: Project[] = [
  { id: "p1", name: "one", path: "/one", threads: 0 },
  { id: "p2", name: "two", path: "/two", threads: 0 },
];

test("a new thread defaults to the project the user is in", () => {
  expect(defaultNewThreadProject(projects, "p2")).toBe("p2");
});

test("a missing or unknown current project falls back to the first project", () => {
  expect(defaultNewThreadProject(projects, null)).toBe("p1");
  expect(defaultNewThreadProject(projects, "gone")).toBe("p1");
});

test("no projects means no default", () => {
  expect(defaultNewThreadProject([], "p1")).toBeNull();
});

const row = (o: Partial<ThreadSummary>): ThreadSummary => ({
  id: "t",
  title: "T",
  messages: 3,
  autoMode: false,
  ...o,
});

test("groups follow the one honest status, including folded decisions", () => {
  const g = groupSuperThreads([
    row({ id: "question", decisions: 1 }),
    row({ id: "ask-legacy", pendingQuestions: 1 }),
    row({ id: "running", runningAgents: 1 }),
    row({ id: "unseen", unseen: true }),
    row({ id: "quiet" }),
    row({ id: "gone", archived: true, decisions: 1 }),
  ]);
  expect(g.attention.map((t) => t.id)).toEqual(["question", "ask-legacy"]);
  expect(g.running.map((t) => t.id)).toEqual(["running"]);
  expect(g.unseen.map((t) => t.id)).toEqual(["unseen"]);
  expect(g.quiet.map((t) => t.id)).toEqual(["quiet"]);
});

test("a scheduled thread with unread output stays in the unseen group", () => {
  const g = groupSuperThreads([
    // threadStatus ranks scheduled above unseen, but the row itself says
    // its finished turn was never seen: "Finished, not seen yet" still fits.
    row({ id: "armed-and-unread", waiting: { dependsOn: [] }, unseen: true }),
    row({ id: "armed-and-read", waiting: { dependsOn: [] } }),
  ]);
  expect(g.unseen.map((t) => t.id)).toEqual(["armed-and-unread"]);
  expect(g.quiet.map((t) => t.id)).toEqual(["armed-and-read"]);
});
