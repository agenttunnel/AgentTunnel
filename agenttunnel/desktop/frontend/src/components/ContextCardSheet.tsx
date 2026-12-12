// A context card opened for reading and editing. The card is shown as rendered
// markdown; Edit swaps in the source. Save writes the card's newest notebook
// entry, which also updates the card (the daemon syncs it).

import { useState } from "react";
import type { Rpc } from "../lib/rpc";
import type { HistoryEntry } from "../lib/history";
import type { ContextCard } from "../lib/contextCompose";
import { useEscapeClose } from "../lib/escape";
import { useDialogFocus } from "../lib/dialogFocus";
import { Markdown } from "./Markdown";

type NotebookKey = { key: string; entries: { index: number; value: string }[] };

export function ContextCardSheet({
  threadId,
  card,
  ownerName,
  rpcRef,
  record,
  onError,
  onAddToGroup,
  onClose,
}: {
  threadId: string;
  card: ContextCard;
  ownerName: string;
  rpcRef: { readonly current: Rpc | null };
  record: (entry: HistoryEntry) => void;
  onError: (message: string) => void;
  /** Puts the card in the active group, as clicking a card did before this sheet. */
  onAddToGroup: () => void;
  onClose: () => void;
}) {
  const [editing, setEditing] = useState(false);
  const [draft, setDraft] = useState(card.text);
  const [saving, setSaving] = useState(false);

  const cancel = () => {
    setEditing(false);
    setDraft(card.text);
  };
  useEscapeClose(() => (editing ? cancel() : onClose()));
  const boxRef = useDialogFocus<HTMLDivElement>();

  /** Calls the daemon on the live connection, so an undo after a reconnect uses the new one. */
  const call = (method: string, params: object) => {
    const rpc = rpcRef.current;
    if (!rpc) return Promise.reject(new Error("Not connected to the daemon"));
    return rpc.call(method, params).then(() => undefined);
  };

  const save = async () => {
    const value = draft;
    if (value === card.text) {
      setEditing(false);
      return;
    }
    if (!value.trim()) {
      onError("A card can't be empty. Remove it from the notebook instead.");
      return;
    }
    const rpc = rpcRef.current;
    if (!rpc) {
      onError("Not connected to the daemon");
      return;
    }
    setSaving(true);
    try {
      // Read the notebook now, not when the sheet opened: an agent may have appended
      // a newer entry since, and the save must replace that one, not an older one.
      const view = await rpc.call<{ keys: NotebookKey[] }>("thread.context.get", { threadId });
      const entries = view.keys?.find((k) => k.key === card.title)?.entries ?? [];
      const last = entries[entries.length - 1];
      if (!last) throw new Error("This card has no notebook entry to save to.");
      const { index } = last;
      const before = last.value;
      const params = (text: string) => ({ threadId, key: card.title, index, value: text });
      await call("thread.context.entry.save", params(value));
      record({
        label: "edit context card",
        threadIds: [threadId],
        undo: () => call("thread.context.entry.save", params(before)),
        redo: () => call("thread.context.entry.save", params(value)),
      });
      setEditing(false);
    } catch (e) {
      onError(e instanceof Error ? e.message : String(e));
    } finally {
      setSaving(false);
    }
  };

  return (
    <div className="overlay" onClick={() => !editing && onClose()}>
      <div
        className="sheet cx-sheet"
        role="dialog"
        aria-modal="true"
        aria-label={card.title}
        tabIndex={-1}
        ref={boxRef}
        onClick={(e) => e.stopPropagation()}
      >
        <div className="sheet-head">
          <span className="cx-sheet-heading">
            <strong>{card.title}</strong>
            <span className="cx-sheet-owner">{ownerName}</span>
          </span>
          <button type="button" onClick={onClose} aria-label="Close">
            Close
          </button>
        </div>
        {editing ? (
          <textarea
            className="cx-sheet-edit"
            aria-label={`Edit ${card.title}`}
            autoFocus
            value={draft}
            onChange={(e) => setDraft(e.target.value)}
            onKeyDown={(e) => {
              if (e.key === "Enter" && (e.metaKey || e.ctrlKey)) save();
            }}
          />
        ) : (
          <div className="cx-sheet-body stream">
            {card.text.trim() === "" ? <div className="empty">This card is empty.</div> : <Markdown text={card.text} />}
          </div>
        )}
        <div className="cx-sheet-foot">
          {editing ? (
            <>
              <button type="button" onClick={cancel} disabled={saving}>
                Cancel
              </button>
              <button type="button" className="primary" onClick={save} disabled={saving}>
                {saving ? "Saving…" : "Save"}
              </button>
            </>
          ) : (
            <>
              <button type="button" onClick={onAddToGroup} title="Put this card in the active group">
                Add to group
              </button>
              <button
                type="button"
                onClick={() => {
                  setDraft(card.text);
                  setEditing(true);
                }}
              >
                Edit
              </button>
            </>
          )}
        </div>
      </div>
    </div>
  );
}
