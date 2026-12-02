// Dragging a thread row onto the thread view splits it. The browser only shows
// a drag's data on drop, so the dragged id also lives here while the drag is
// on; the data type marks the drag as ours, so other drags stay inert.

const THREAD_DRAG_TYPE = "application/x-agenttunnel-thread";

type DragLike = { dataTransfer: DataTransfer | null };

let dragged: string | null = null;

export function beginThreadDrag(e: DragLike, threadId: string) {
  dragged = threadId;
  if (!e.dataTransfer) return;
  e.dataTransfer.effectAllowed = "move";
  e.dataTransfer.setData(THREAD_DRAG_TYPE, threadId);
}

export function endThreadDrag() {
  dragged = null;
}

/** Whether a drag over the view carries a thread row. */
export function isThreadDrag(e: DragLike): boolean {
  return !!e.dataTransfer && Array.from(e.dataTransfer.types).includes(THREAD_DRAG_TYPE);
}

/** The thread a drop carries, or null when the drop is not a thread row. */
export function droppedThreadId(e: DragLike): string | null {
  if (!isThreadDrag(e)) return null;
  return dragged ?? e.dataTransfer?.getData(THREAD_DRAG_TYPE) ?? null;
}
