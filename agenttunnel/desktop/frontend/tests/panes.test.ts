// Smoke for the split layout tree. Run with: npm test (bun test tests).
import { expect, test } from "bun:test";
import {
  closePane,
  dropThread,
  focusPane,
  focusedPane,
  followThread,
  initialLayout,
  leafPane,
  leaves,
  nearestSide,
  paneRects,
  removePane,
  splitFocused,
  splitPane,
  type PaneLayout,
} from "../src/lib/panes";

const threadsOf = (l: PaneLayout) => leaves(l.root).map((p) => p.threadId);

test("a split puts the new pane on the chosen side of the target", () => {
  const a = leafPane("A", "a");
  const b = leafPane("B", "b");
  expect(splitPane(a, "a", "right", b)).toEqual({ kind: "split", axis: "row", a, b });
  expect(splitPane(a, "a", "left", b)).toEqual({ kind: "split", axis: "row", a: b, b: a });
  expect(splitPane(a, "a", "bottom", b)).toEqual({ kind: "split", axis: "column", a, b });
  expect(splitPane(a, "a", "top", b)).toEqual({ kind: "split", axis: "column", a: b, b: a });
});

test("splitting focused clones its thread into a new focused pane", () => {
  const start = initialLayout("A");
  const next = splitFocused(start, "right");
  expect(threadsOf(next)).toEqual(["A", "A"]);
  expect(focusedPane(next).id).not.toBe(start.focusedId);
  expect(focusedPane(next).threadId).toBe("A");
});

test("n panes tile horizontally and vertically under nested splits", () => {
  let l = initialLayout("A");
  l = splitFocused(l, "right");
  l = followThread(l, "B");
  l = splitFocused(l, "bottom");
  l = followThread(l, "C");
  l = splitFocused(l, "right");
  l = followThread(l, "D");
  expect(threadsOf(l)).toEqual(["A", "B", "C", "D"]);
  const rects = paneRects(l.root);
  expect(rects.size).toBe(4);
  // Each rect is a fraction of the window, and the four together cover it.
  const area = [...rects.values()].reduce((s, r) => s + r.w * r.h, 0);
  expect(area).toBeCloseTo(1, 10);
});

test("paneRects gives equal halves and positions the second half", () => {
  const a = leafPane("A", "a");
  const b = leafPane("B", "b");
  const c = leafPane("C", "c");
  const root = splitPane(splitPane(a, "a", "right", b), "b", "bottom", c);
  const rects = paneRects(root);
  expect(rects.get("a")).toEqual({ x: 0, y: 0, w: 0.5, h: 1 });
  expect(rects.get("b")).toEqual({ x: 0.5, y: 0, w: 0.5, h: 0.5 });
  expect(rects.get("c")).toEqual({ x: 0.5, y: 0.5, w: 0.5, h: 0.5 });
});

test("removing a pane lets its sibling take the parent's place", () => {
  const a = leafPane("A", "a");
  const b = leafPane("B", "b");
  const root = splitPane(a, "a", "right", b);
  expect(removePane(root, "b")).toEqual(a);
  expect(removePane(root, "a")).toEqual(b);
  expect(removePane(a, "a")).toBeNull();
});

test("the focused pane follows the open thread", () => {
  let l = splitFocused(initialLayout("A"), "right");
  l = followThread(l, "X");
  expect(threadsOf(l)).toEqual(["A", "X"]);
  expect(focusedPane(l).threadId).toBe("X");
});

test("opening a thread another pane shows focuses that pane instead of duplicating it", () => {
  let l = followThread(splitFocused(initialLayout("A"), "right"), "B");
  const other = leaves(l.root).find((p) => p.threadId === "A")!;
  l = focusPane(l, other.id);
  expect(focusedPane(l).threadId).toBe("A");
  l = followThread(l, "B");
  expect(focusedPane(l).threadId).toBe("B");
  expect(threadsOf(l)).toEqual(["A", "B"]);
});

test("clearing the open thread resets to one empty pane", () => {
  const l = followThread(splitFocused(initialLayout("A"), "right"), null);
  expect(leaves(l.root).length).toBe(1);
  expect(threadsOf(l)).toEqual([null]);
});

test("dropping a thread splits the target on the drop side and focuses the new pane", () => {
  const l = initialLayout("A");
  const target = l.focusedId;
  const next = dropThread(l, "B", target, "bottom");
  expect(threadsOf(next)).toEqual(["A", "B"]);
  expect(focusedPane(next).threadId).toBe("B");
  expect(paneRects(next.root).get(focusedPane(next).id)).toEqual({ x: 0, y: 0.5, w: 1, h: 0.5 });
});

test("dropping a thread already shown elsewhere moves it instead of duplicating it", () => {
  let l = followThread(splitFocused(initialLayout("A"), "right"), "B");
  const a = leaves(l.root).find((p) => p.threadId === "A")!;
  const b = leaves(l.root).find((p) => p.threadId === "B")!;
  const next = dropThread(l, "A", b.id, "bottom");
  expect(threadsOf(next).sort()).toEqual(["A", "B"]);
  expect(leaves(next.root).length).toBe(2);
  expect(focusedPane(next).threadId).toBe("A");
  expect(a.id).not.toBe(b.id);
});

test("dropping a thread on its own pane changes nothing", () => {
  const l = initialLayout("A");
  expect(dropThread(l, "A", l.focusedId, "right")).toBe(l);
});

test("closing a pane keeps the others; the last pane stays", () => {
  let l = followThread(splitFocused(initialLayout("A"), "right"), "B");
  const toClose = leaves(l.root).find((p) => p.threadId === "A")!.id;
  l = closePane(l, toClose);
  expect(threadsOf(l)).toEqual(["B"]);
  expect(closePane(l, l.focusedId)).toBe(l);
});

test("closing the focused pane focuses the first remaining one", () => {
  const l = followThread(splitFocused(initialLayout("A"), "right"), "B");
  const next = closePane(l, l.focusedId);
  expect(focusedPane(next).threadId).toBe("A");
});

test("nearestSide picks the edge the point is closest to", () => {
  expect(nearestSide(0.1, 0.5)).toBe("left");
  expect(nearestSide(0.9, 0.5)).toBe("right");
  expect(nearestSide(0.5, 0.1)).toBe("top");
  expect(nearestSide(0.5, 0.9)).toBe("bottom");
  // 0.8 down is 0.2 from the bottom edge, nearer than the 0.3 from the left.
  expect(nearestSide(0.3, 0.8)).toBe("bottom");
});
