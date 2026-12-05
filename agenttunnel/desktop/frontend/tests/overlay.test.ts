// The launcher overlay's list model.
// Run with: npm test (bun test tests, no extra dependencies).
import { expect, test } from "bun:test";
import { lastReply, overlayItems, preferredProject, type OverlayThread } from "../src/lib/overlay";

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

test("an empty query lists threads most urgent first, keeping newest-first among equals", () => {
  const threads = [
    t("idle-new"),
    t("running", { runningAgents: 1 }),
    t("idle-old"),
    t("done", { unseen: true }),
    t("asking", { pendingQuestions: 1, runningAgents: 1 }),
  ];
  const keys = overlayItems("", projects, threads).map((i) => i.key);
  expect(keys).toEqual(["thread:asking", "thread:done", "thread:running", "thread:idle-new", "thread:idle-old"]);
});

test("archived threads never show", () => {
  const items = overlayItems("", projects, [t("a", { archived: true }), t("b")]);
  expect(items.map((i) => i.key)).toEqual(["thread:b"]);
});

test("a query offers to start it in the preferred project first, then matches, then other projects", () => {
  const threads = [t("fix login", { projectId: "p2" }), t("add overlay")];
  const items = overlayItems("overlay", projects, threads);
  expect(items.map((i) => i.key)).toEqual(["new:p2", "thread:add overlay", "new:p1"]);
  const first = items[0];
  expect(first.kind === "new" && first.prompt).toBe("overlay");
});

test("the preferred project is the newest live thread's, else the first project", () => {
  expect(preferredProject([t("x", { projectId: "p2", archived: true }), t("y")], projects)?.id).toBe("p1");
  expect(preferredProject([], projects)?.id).toBe("p1");
  expect(preferredProject([t("x", { projectId: "gone" })], [])).toBeUndefined();
});

test("the list is capped", () => {
  const threads = Array.from({ length: 10 }, (_, i) => t(`t${i}`));
  expect(overlayItems("", projects, threads, 3)).toHaveLength(3);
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
