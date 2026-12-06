// Auto-open detection: tool calls that finish by producing a markdown file.
import { expect, test } from "bun:test";
import { createMarkdownWriteTracker, readerPath } from "../src/lib/markdownWrites";

test("a write that completes produces its markdown path", () => {
  const tracker = createMarkdownWriteTracker();
  expect(tracker.observe("a1", { id: "t1", name: "Write", path: "docs/plan.md", status: "running" })).toBeNull();
  expect(tracker.observe("a1", { id: "t1", status: "done" })).toBe("docs/plan.md");
});

test("a harness that reports only the finished call still produces", () => {
  const tracker = createMarkdownWriteTracker();
  expect(tracker.observe("a1", { id: "t1", name: "apply_patch", path: "docs/plan.md", status: "done" })).toBe(
    "docs/plan.md",
  );
});

test("reads, failed writes, and other agents' ids do not produce", () => {
  const tracker = createMarkdownWriteTracker();
  expect(tracker.observe("a1", { id: "t1", name: "Read", path: "docs/plan.md", status: "running" })).toBeNull();
  expect(tracker.observe("a1", { id: "t1", status: "done" })).toBeNull();

  expect(tracker.observe("a1", { id: "t2", name: "Edit", path: "docs/plan.md", status: "running" })).toBeNull();
  expect(tracker.observe("a1", { id: "t2", status: "failed" })).toBeNull();
  // The failed call is forgotten, so a later unrelated result cannot open it.
  expect(tracker.observe("a1", { id: "t2", status: "done" })).toBeNull();

  // An id reused by another agent is a different call.
  expect(tracker.observe("a2", { id: "t3", status: "done" })).toBeNull();
});

test("a produced path is normalized for the reader", () => {
  const tracker = createMarkdownWriteTracker();
  tracker.observe("a1", { id: "t1", name: "Edit", path: "./docs/../plan.md", status: "running" });
  expect(tracker.observe("a1", { id: "t1", status: "done" })).toBe("plan.md");
});

test("readerPath keeps project-relative paths and strips the thread's roots", () => {
  const roots = { worktree: "/Users/me/repo.worktrees/thread-1", project: "/Users/me/repo" };
  expect(readerPath("docs/plan.md", roots)).toBe("docs/plan.md");
  expect(readerPath("/Users/me/repo.worktrees/thread-1/docs/plan.md", roots)).toBe("docs/plan.md");
  expect(readerPath("C:\\work\\docs\\plan.md", { project: "C:/work" })).toBe("docs/plan.md");
});

test("readerPath refuses paths outside the thread and escaping relatives", () => {
  const roots = { worktree: "/Users/me/wt", project: "/Users/me/repo" };
  expect(readerPath("/tmp/other.md", roots)).toBeNull();
  expect(readerPath("../outside.md", roots)).toBeNull();
  expect(readerPath("docs/plan.txt", roots)).toBeNull();
  expect(readerPath("", roots)).toBeNull();
});
