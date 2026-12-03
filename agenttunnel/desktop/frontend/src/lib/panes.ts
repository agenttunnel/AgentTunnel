// The thread view's split layout: a binary tree of panes. Every split is an
// equal half, and a tree nests to any depth, so n panes tile horizontally and
// vertically. Exactly one pane is focused; it carries the full thread view and
// its thread is the open thread. The rest show their threads read-only.
// Pure, so the tree rules are tested without React.

export type Side = "left" | "right" | "top" | "bottom";
export type Axis = "row" | "column";

export type PaneLeaf = { kind: "pane"; id: string; threadId: string | null };
export type PaneSplit = { kind: "split"; axis: Axis; a: PaneNode; b: PaneNode };
export type PaneNode = PaneLeaf | PaneSplit;

export type PaneLayout = { root: PaneNode; focusedId: string };

/** A pane's box as fractions of the whole view, 0 to 1. */
export type PaneRect = { x: number; y: number; w: number; h: number };

let nextPaneId = 1;

export function newPaneId(): string {
  return `pane-${nextPaneId++}`;
}

export function leafPane(threadId: string | null, id: string = newPaneId()): PaneLeaf {
  return { kind: "pane", id, threadId };
}

/** A fresh layout: one pane showing `threadId`, focused. */
export function initialLayout(threadId: string | null): PaneLayout {
  const root = leafPane(threadId);
  return { root, focusedId: root.id };
}

export function leaves(node: PaneNode): PaneLeaf[] {
  return node.kind === "pane" ? [node] : [...leaves(node.a), ...leaves(node.b)];
}

export function findPane(node: PaneNode, id: string): PaneLeaf | null {
  if (node.kind === "pane") return node.id === id ? node : null;
  return findPane(node.a, id) ?? findPane(node.b, id);
}

/** The focused pane, or the first one when the focus id is stale. */
export function focusedPane(layout: PaneLayout): PaneLeaf {
  return findPane(layout.root, layout.focusedId) ?? leaves(layout.root)[0];
}

/** Puts `pane` beside the leaf `targetId` on `side`; the target keeps its place. */
export function splitPane(node: PaneNode, targetId: string, side: Side, pane: PaneLeaf): PaneNode {
  if (node.kind === "pane") {
    if (node.id !== targetId) return node;
    const axis: Axis = side === "left" || side === "right" ? "row" : "column";
    const before = side === "left" || side === "top";
    return { kind: "split", axis, a: before ? pane : node, b: before ? node : pane };
  }
  const a = splitPane(node.a, targetId, side, pane);
  const b = splitPane(node.b, targetId, side, pane);
  return a === node.a && b === node.b ? node : { ...node, a, b };
}

/** Removes a leaf; its sibling takes the parent's place. Null when the leaf was the whole tree. */
export function removePane(node: PaneNode, id: string): PaneNode | null {
  if (node.kind === "pane") return node.id === id ? null : node;
  const a = removePane(node.a, id);
  const b = removePane(node.b, id);
  if (a === null) return b;
  if (b === null) return a;
  return a === node.a && b === node.b ? node : { ...node, a, b };
}

export function setPaneThread(node: PaneNode, id: string, threadId: string | null): PaneNode {
  if (node.kind === "pane") return node.id === id && node.threadId !== threadId ? { ...node, threadId } : node;
  const a = setPaneThread(node.a, id, threadId);
  const b = setPaneThread(node.b, id, threadId);
  return a === node.a && b === node.b ? node : { ...node, a, b };
}

/** Each leaf's box. Splits are equal halves, so a pane's box follows from its path. */
export function paneRects(
  node: PaneNode,
  rect: PaneRect = { x: 0, y: 0, w: 1, h: 1 },
  out: Map<string, PaneRect> = new Map(),
): Map<string, PaneRect> {
  if (node.kind === "pane") {
    out.set(node.id, rect);
    return out;
  }
  if (node.axis === "row") {
    const half = rect.w / 2;
    paneRects(node.a, { x: rect.x, y: rect.y, w: half, h: rect.h }, out);
    paneRects(node.b, { x: rect.x + half, y: rect.y, w: half, h: rect.h }, out);
  } else {
    const half = rect.h / 2;
    paneRects(node.a, { x: rect.x, y: rect.y, w: rect.w, h: half }, out);
    paneRects(node.b, { x: rect.x, y: rect.y + half, w: rect.w, h: half }, out);
  }
  return out;
}

/** The side a point is nearest to, from its fractions (0 to 1) across a pane.
 * A drop splits the pane on that side, so the zone is whichever edge is closest. */
export function nearestSide(fx: number, fy: number): Side {
  const dist: [Side, number][] = [
    ["left", fx],
    ["right", 1 - fx],
    ["top", fy],
    ["bottom", 1 - fy],
  ];
  let best = dist[0];
  for (const d of dist) if (d[1] < best[1]) best = d;
  return best[0];
}

/** Follows the open thread: the focused pane takes it, unless another pane
 * already shows it, which then takes the focus. Null clears to one empty pane. */
export function followThread(layout: PaneLayout, threadId: string | null): PaneLayout {
  if (threadId === null) return initialLayout(null);
  const focused = focusedPane(layout);
  if (focused.threadId === threadId) {
    return focused.id === layout.focusedId ? layout : { ...layout, focusedId: focused.id };
  }
  const holder = leaves(layout.root).find((p) => p.threadId === threadId);
  if (holder) return { ...layout, focusedId: holder.id };
  return { root: setPaneThread(layout.root, focused.id, threadId), focusedId: focused.id };
}

/** Focuses a pane. The caller opens its thread. */
export function focusPane(layout: PaneLayout, id: string): PaneLayout {
  return findPane(layout.root, id) ? { ...layout, focusedId: id } : layout;
}

/** Splits the focused pane. The new pane shows the same thread and takes focus,
 * so the user picks what goes in it, the way a new terminal pane starts empty. */
export function splitFocused(layout: PaneLayout, side: Side): PaneLayout {
  const focused = focusedPane(layout);
  const pane = leafPane(focused.threadId);
  return { root: splitPane(layout.root, focused.id, side, pane), focusedId: pane.id };
}

/** Splits a pane with a thread dropped on it. A thread already shown in another
 * pane moves here rather than appearing twice. Dropping a thread on its own
 * pane changes nothing. */
export function dropThread(layout: PaneLayout, threadId: string, targetId: string, side: Side): PaneLayout {
  const target = findPane(layout.root, targetId);
  if (!target) return layout;
  const source = leaves(layout.root).find((p) => p.threadId === threadId);
  if (source?.id === targetId) return layout;
  const without = source ? removePane(layout.root, source.id) : layout.root;
  if (!without) return layout;
  const pane = leafPane(threadId);
  return { root: splitPane(without, targetId, side, pane), focusedId: pane.id };
}

/** Closes a pane. The last pane stays. Closing the focused pane focuses the
 * first remaining one; the caller opens its thread. */
export function closePane(layout: PaneLayout, id: string): PaneLayout {
  const root = removePane(layout.root, id);
  if (!root) return layout;
  const focusedId = layout.focusedId === id ? leaves(root)[0].id : layout.focusedId;
  return { root, focusedId };
}
