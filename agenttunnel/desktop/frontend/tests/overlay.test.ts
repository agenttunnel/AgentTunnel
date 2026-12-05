// The launcher overlay's list and preview model.
// Run with: npm test (bun test tests, no extra dependencies).
import { expect, test } from "bun:test";
import {
  lastReply,
  overlayCounts,
  overlayItems,
  overlayProgress,
  overlaySections,
  preferredProject,
  type OverlayThread,
} from "../src/lib/overlay";

const projects = [
  { id: "p1", name: "agenttunnel" },
  { id: "p2", name: "website" },
];
const t = (id: string, extra: Partial<OverlayThread> = {}): OverlayThread => ({
  id,
  title: id,
  projectId: "p1",
  messages: 2,
  ...extra,
});
const keys = (query: string, threads: OverlayThread[]) => overlayItems(overlaySections(query, projects, threads)).map((i) => i.key);

test("an empty query lists threads most urgent first, keeping newest-first among equals", () => {
  const threads = [
    t("idle-new"),
    t("running", { runningAgents: 1 }),
    t("idle-old"),
    t("done", { unseen: true }),
    t("asking", { pendingQuestions: 1, runningAgents: 1 }),
  ];
  expect(keys("", threads)).toEqual([
    "thread:asking",
    "thread:done",
    "thread:running",
    "thread:idle-new",
    "thread:idle-old",
  ]);
});

test("archived threads never show", () => {
  expect(keys("", [t("a", { archived: true }), t("b")])).toEqual(["thread:b"]);
});

test("a query leads with start rows, then the matching threads", () => {
  const threads = [t("fix login", { projectId: "p2" }), t("add overlay")];
  const sections = overlaySections("overlay", projects, threads);
  expect(sections.map((s) => s.title)).toEqual(["Start a thread", "Threads"]);
  expect(overlayItems(sections).map((i) => i.key)).toEqual(["new:p2", "new:p1", "thread:add overlay"]);
  const first = overlayItems(sections)[0];
  expect(first.kind === "new" && first.prompt).toBe("overlay");
});

test("the preferred project is the newest live thread's, else the first project", () => {
  expect(preferredProject([t("x", { projectId: "p2", archived: true }), t("y")], projects)?.id).toBe("p1");
  expect(preferredProject([], projects)?.id).toBe("p1");
  expect(preferredProject([t("x", { projectId: "gone" })], [])).toBeUndefined();
});

test("the list is capped across sections", () => {
  const threads = Array.from({ length: 10 }, (_, i) => t(`t${i}`));
  expect(overlayItems(overlaySections("", projects, threads, 3))).toHaveLength(3);
  // A query's start rows count against the same budget.
  expect(overlayItems(overlaySections("t", projects, threads, 3))).toHaveLength(3);
});

test("the last reply is the newest lead message", () => {
  const messages = [
    { author: "user", text: "do it" },
    { author: "orchestrator", text: "first" },
    { author: "solo", text: "second" },
    { author: "user", text: "and more" },
  ];
  expect(lastReply(messages)).toBe("second");
  expect(lastReply(null)).toBeUndefined();
});

test("progress prefers the loaded detail and falls back to the list row", () => {
  const row = t("x", { runningAgents: 2, agents: 5 });
  expect(overlayProgress(row, null)).toMatchObject({ agentsRunning: 2, agentsTotal: 5 });
  const detail = {
    tasks: [{ status: "done" }, { status: "doing" }],
    agents: {
      a: { status: "running" },
      b: { status: "succeeded" },
      c: { status: "failed" },
    },
  };
  expect(overlayProgress(row, detail)).toEqual({
    tasksDone: 1,
    tasksTotal: 2,
    agentsRunning: 1,
    agentsDone: 1,
    agentsFailed: 1,
    agentsTotal: 3,
  });
});

test("counts separate what needs the user from what is merely working", () => {
  const threads = [
    t("a", { pendingQuestions: 1 }),
    t("b", { runningAgents: 1 }),
    t("c", { unseen: true }),
    t("d", { pendingQuestions: 2 }),
  ];
  const counts = overlayCounts(
    overlayItems(overlaySections("", projects, threads)).flatMap((i) => (i.kind === "thread" ? [i] : [])),
  );
  expect(counts).toEqual({ asking: 2, running: 1, unseen: 1 });
});
