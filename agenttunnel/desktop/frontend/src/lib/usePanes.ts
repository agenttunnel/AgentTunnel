// The split layout's state for the thread view. The open thread stays the
// source of truth: App sets it from every place a thread opens, and the focused
// pane follows it. Layout changes that move the focus route their thread
// through selectThread, so they open it the same way a sidebar click does.

import { useCallback, useEffect, useRef, useState } from "react";
import {
  closePane,
  dropThread,
  focusPane,
  followThread,
  focusedPane,
  findPane,
  initialLayout,
  splitFocused,
  type PaneLayout,
  type Side,
} from "./panes";

export function usePanes(activeId: string | null, selectThread: (id: string | null) => void) {
  const [layout, setLayout] = useState<PaneLayout>(() => initialLayout(activeId));
  const layoutRef = useRef(layout);
  layoutRef.current = layout;
  const activeRef = useRef(activeId);
  activeRef.current = activeId;
  // Read through a ref so the actions keep one identity across renders.
  const selectRef = useRef(selectThread);
  selectRef.current = selectThread;

  // A thread opened by any other path lands in the focused pane.
  useEffect(() => {
    setLayout((prev) => followThread(prev, activeId));
  }, [activeId]);

  /** Applies a layout change, then opens the thread the new focus shows if it
   * is not the open one already. */
  const commit = useCallback(
    (next: PaneLayout) => {
      layoutRef.current = next;
      setLayout(next);
      const threadId = focusedPane(next).threadId;
      // Null would drop the whole view to the thread list, so it never opens.
      if (threadId !== null && threadId !== activeRef.current) selectRef.current(threadId);
    },
    [],
  );

  const split = useCallback(
    (side: Side) => {
      if (!activeRef.current) return;
      commit(splitFocused(layoutRef.current, side));
    },
    [commit],
  );

  const focus = useCallback(
    (id: string) => {
      if (!findPane(layoutRef.current.root, id)) return;
      commit(focusPane(layoutRef.current, id));
    },
    [commit],
  );

  const drop = useCallback(
    (threadId: string, targetId: string, side: Side) => {
      commit(dropThread(layoutRef.current, threadId, targetId, side));
    },
    [commit],
  );

  const close = useCallback(
    (id: string) => {
      commit(closePane(layoutRef.current, id));
    },
    [commit],
  );

  return { layout, split, focus, drop, close };
}
