// The two sheets a turn's actions open: the rewind choice, and that turn's
// read-only diff. Both use the rename sheet's markup and the shared Escape and
// focus helpers, so they close and trap focus like every other dialog.

import { memo, useEffect, useState } from "react";
import { useEscapeClose } from "../lib/escape";
import { useDialogFocus } from "../lib/dialogFocus";
import { useLatestCallback } from "../lib/store";
import { DiffView, type CommentLike, type DiffLike } from "./DiffView";
import type { ReviewThreadLike } from "./ReviewThreads";

/** The rewind choice. Cancel takes focus first, so Enter never rewinds by accident. */
export const RewindDialog = memo(function RewindDialog({
  onRewind,
  onCancel,
}: {
  onRewind: (restoreFiles: boolean) => void;
  onCancel: () => void;
}) {
  useEscapeClose(onCancel);
  const box = useDialogFocus<HTMLDivElement>();
  return (
    <div className="overlay" onClick={onCancel}>
      <div
        className="sheet"
        role="dialog"
        aria-modal="true"
        aria-label="Rewind here"
        tabIndex={-1}
        ref={box}
        onClick={(e) => e.stopPropagation()}
      >
        <div className="sheet-head">
          <strong>Rewind here</strong>
        </div>
        <div className="sheet-body">
          <p className="hint">
            This removes this prompt and everything after it from the conversation. The prompt
            returns to the composer. Conversation and files also restores the worktree to how it
            was before this turn; your current files are kept as a snapshot.
          </p>
          <div className="sheet-actions">
            <button autoFocus onClick={onCancel}>
              Cancel
            </button>
            <button onClick={() => onRewind(false)}>Conversation only</button>
            <button className="danger" onClick={() => onRewind(true)}>
              Conversation and files
            </button>
          </div>
        </div>
      </div>
    </div>
  );
});

// DiffView is read-only here: no comments, threads or draft, so these never change.
const NO_COMMENTS: CommentLike[] = [];
const NO_THREADS = new Map<string, ReviewThreadLike[]>();
const NO_PEOPLE = { agents: null, roleNames: {} };
const noop = () => undefined;

/** One turn's diff, read-only. `load` runs on open, on Refresh and on Retry; a
 * null result means the thread changed under it, so the sheet shows nothing.
 * Every prop is stable, so an open sheet does not re-render on each stream event. */
export const TurnChangesDialog = memo(function TurnChangesDialog({
  threadId,
  checkpointId,
  load,
  onClose,
}: {
  threadId: string;
  checkpointId: string;
  load: (threadId: string, checkpointId: string) => Promise<DiffLike | null>;
  onClose: () => void;
}) {
  const latestLoad = useLatestCallback(load);
  const [diff, setDiff] = useState<DiffLike | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [loading, setLoading] = useState(true);
  const [round, setRound] = useState(0);

  useEffect(() => {
    let stale = false;
    setLoading(true);
    setError(null);
    latestLoad(threadId, checkpointId)
      .then((next) => {
        if (!stale && next) setDiff(next);
      })
      .catch((e: unknown) => {
        if (stale) return;
        setDiff(null);
        setError(e instanceof Error ? e.message : String(e));
      })
      .finally(() => {
        if (!stale) setLoading(false);
      });
    return () => {
      stale = true;
    };
  }, [round, latestLoad, threadId, checkpointId]);

  useEscapeClose(onClose);
  const box = useDialogFocus<HTMLDivElement>();
  return (
    <div className="overlay" onClick={onClose}>
      <div
        className="sheet wide"
        role="dialog"
        aria-modal="true"
        aria-label="Changes this turn"
        tabIndex={-1}
        ref={box}
        onClick={(e) => e.stopPropagation()}
      >
        <div className="sheet-head">
          <strong>Changes this turn</strong>
          <button onClick={onClose}>Close</button>
        </div>
        <div className="sheet-body">
          {error && (
            <div className="err-text">
              {error} <button onClick={() => setRound((n) => n + 1)}>Retry</button>
            </div>
          )}
          {!error && loading && !diff && <div className="empty-state">Loading changes…</div>}
          {!error && diff && (
            <DiffView
              diff={diff}
              title="This turn"
              comments={NO_COMMENTS}
              draft={null}
              emptyText="This turn changed no files."
              idPrefix="turn-changes-"
              onLineClick={noop}
              onDraftBody={noop}
              onAddComment={noop}
              onCancelDraft={noop}
              onRefresh={() => setRound((n) => n + 1)}
              threads={NO_THREADS}
              people={NO_PEOPLE}
            />
          )}
        </div>
      </div>
    </div>
  );
});
