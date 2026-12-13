// Pure tests for grouping deliverables by the thread that issued them.
// Run with: bun test tests
import { expect, test } from "bun:test";
import { groupDeliverables, isHtmlDeliverable, type Deliverable } from "../src/lib/deliverables";

const item = (threadId: string, name: string, projectId = "p1"): Deliverable => ({
  projectId,
  threadId,
  path: `.deliverables/${threadId}/${name}`,
  name,
  size: 1,
  modifiedAt: "2026-12-08T00:00:00Z",
});

test("groups each thread's files and orders groups by their newest file", () => {
  // Input is newest first, as deliverable.list returns it.
  const groups = groupDeliverables([
    item("b", "turn-3.md"),
    item("a", "turn-2.md"),
    item("b", "turn-1.md"),
    item("c", "turn-1.md", "p2"),
  ]);
  expect(groups.map((g) => g.threadId)).toEqual(["b", "a", "c"]);
  expect(groups[0].files.map((f) => f.name)).toEqual(["turn-3.md", "turn-1.md"]);
  expect(groups[2].projectId).toBe("p2");
});

test("no deliverables means no groups", () => {
  expect(groupDeliverables([])).toEqual([]);
});

test("HTML deliverables are told apart from markdown by name", () => {
  expect(isHtmlDeliverable("report.html")).toBe(true);
  expect(isHtmlDeliverable("Report.HTML")).toBe(true);
  expect(isHtmlDeliverable("turn-1.md")).toBe(false);
  expect(isHtmlDeliverable("notes.htm.md")).toBe(false);
});
