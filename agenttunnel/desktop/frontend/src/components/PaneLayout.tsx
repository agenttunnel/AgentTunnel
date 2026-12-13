// The thread view's panes. Every pane is an absolutely positioned cell in one
// stable container, placed from the layout tree. The focused pane's cell keeps
// its React identity while the layout changes, so splitting or focusing never
// remounts the thread view, which holds unsaved editor buffers and the
// composer's state. Panes are drop targets: a thread row dropped on a pane
// splits it on the side the pointer is nearest.

import { useEffect, useMemo, useState, type DragEvent, type ReactNode } from "react";
import type { ThreadSummary } from "../lib/appTypes";
import type { Rpc } from "../lib/rpc";
import { droppedThreadId, endThreadDrag, isThreadDrag } from "../lib/threadDrag";
import { leaves, nearestSide, paneRects, type PaneLayout as Layout, type PaneLeaf, type Side } from "../lib/panes";
import { threadStatus, STATUS_LABEL } from "../lib/threadStatus";
import { ThreadPane } from "./ThreadPane";

const pct = (fraction: number) => `${fraction * 100}%`;

/** Which side of a pane the pointer is over, from its box on screen. */
function sideAt(e: DragEvent<HTMLDivElement>): Side {
  const r = e.currentTarget.getBoundingClientRect();
  return nearestSide((e.clientX - r.left) / (r.width || 1), (e.clientY - r.top) / (r.height || 1));
}

export function PaneLayout({
  layout,
  threads,
  rpc,
  resync,
  renderFocused,
  onFocus,
  onClose,
  onDrop,
}: {
  layout: Layout;
  threads: ThreadSummary[];
  rpc: Rpc | null;
  resync: number;
  /** The focused pane's full thread view. */
  renderFocused: () => ReactNode;
  onFocus: (paneId: string) => void;
  onClose: (paneId: string) => void;
  onDrop: (threadId: string, targetId: string, side: Side) => void;
}) {
  const rects = useMemo(() => paneRects(layout.root), [layout.root]);
  const all = useMemo(() => leaves(layout.root), [layout.root]);
  const split = all.length > 1;
  const focused = all.find((p) => p.id === layout.focusedId) ?? all[0];
  const byId = useMemo(() => new Map(threads.map((t) => [t.id, t])), [threads]);
  const [hover, setHover] = useState<{ id: string; side: Side } | null>(null);

  // A drag that ends outside any pane must not leave its zone lit.
  useEffect(() => {
    const clear = () => setHover(null);
    window.addEventListener("dragend", clear);
    window.addEventListener("drop", clear);
    return () => {
      window.removeEventListener("dragend", clear);
      window.removeEventListener("drop", clear);
    };
  }, []);

  const dragOver = (leaf: PaneLeaf) => (e: DragEvent<HTMLDivElement>) => {
    if (!isThreadDrag(e)) return;
    e.preventDefault();
    if (e.dataTransfer) e.dataTransfer.dropEffect = "move";
    const side = sideAt(e);
    setHover((h) => (h?.id === leaf.id && h.side === side ? h : { id: leaf.id, side }));
  };

  const dragLeave = (leaf: PaneLeaf) => (e: DragEvent<HTMLDivElement>) => {
    if (e.currentTarget.contains(e.relatedTarget as Node | null)) return;
    setHover((h) => (h?.id === leaf.id ? null : h));
  };

  const drop = (leaf: PaneLeaf) => (e: DragEvent<HTMLDivElement>) => {
    const threadId = droppedThreadId(e);
    if (!threadId) return;
    e.preventDefault();
    const side = sideAt(e);
    setHover(null);
    endThreadDrag();
    onDrop(threadId, leaf.id, side);
  };

  const cell = (leaf: PaneLeaf, key: string, isFocused: boolean, body: ReactNode) => {
    const r = rects.get(leaf.id);
    const summary = leaf.threadId ? byId.get(leaf.threadId) : undefined;
    // A focused pane is being read, so the unread legs of the folded decisions
    // count are discharged there; questions still read "asking" on their own.
    const status = summary
      ? threadStatus({
          ...summary,
          unseen: isFocused ? false : summary.unseen,
          decisions: isFocused ? 0 : summary.decisions,
        })
      : null;
    return (
      <div
        key={key}
        className={`pane-cell${isFocused ? " focused" : ""}`}
        style={{
          left: pct(r?.x ?? 0),
          top: pct(r?.y ?? 0),
          width: pct(r?.w ?? 1),
          height: pct(r?.h ?? 1),
        }}
        onMouseDown={isFocused || !split ? undefined : () => onFocus(leaf.id)}
        onDragOver={dragOver(leaf)}
        onDragLeave={dragLeave(leaf)}
        onDrop={drop(leaf)}
      >
        {split && (
          <div className={`pane-bar${isFocused ? " on" : ""}`}>
            <span className="pane-title" title={summary?.title}>
              {summary?.title ?? "Missing thread"}
            </span>
            {status && status !== "idle" && (
              <span className={`status-chip ${status}`}>{STATUS_LABEL[status]}</span>
            )}
            <button
              type="button"
              className="pane-x"
              aria-label="Close pane"
              title="Close pane"
              // Closing must not focus the pane first: that would open its thread for a moment.
              onMouseDown={(e) => e.stopPropagation()}
              onClick={(e) => {
                e.stopPropagation();
                onClose(leaf.id);
              }}
            >
              ×
            </button>
          </div>
        )}
        {body}
        {hover?.id === leaf.id && <div className={`pane-drop ${hover.side}`} aria-hidden="true" />}
      </div>
    );
  };

  return (
    <div className={`pane-root${split ? " split" : ""}`}>
      {cell(focused, "focused", true, renderFocused())}
      {all
        .filter((p) => p.id !== focused.id)
        .map((p) => cell(p, p.id, false, p.threadId ? <ThreadPane rpc={rpc} resync={resync} threadId={p.threadId} /> : null))}
    </div>
  );
}
