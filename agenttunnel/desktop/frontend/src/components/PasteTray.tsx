import { useEffect, useState } from "react";
import { copyText } from "../lib/clipboard";

/** One pasted block of the draft. `inMessage` is false once its token has been removed. */
export type PasteEntry = { id: number; text: string; inMessage: boolean };

const PREVIEW_LINES = 3;
const PREVIEW_CHARS = 240;

/** Every pasted block in the draft, so text removed from the message can still be found, copied, or put back. */
export function PasteTray({
  entries,
  onInsert,
  onClose,
}: {
  entries: PasteEntry[];
  onInsert: (id: number) => void;
  onClose: () => void;
}) {
  const [copied, setCopied] = useState<{ id: number; ok: boolean } | null>(null);
  useEffect(() => {
    if (!copied) return;
    const timer = window.setTimeout(() => setCopied(null), 1500);
    return () => window.clearTimeout(timer);
  }, [copied]);
  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      if (e.key === "Escape") onClose();
    };
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, [onClose]);

  const copy = async (e: PasteEntry) => {
    setCopied({ id: e.id, ok: await copyText(e.text) });
  };

  return (
    <div className="paste-tray" role="dialog" aria-label="Pasted text">
      <div className="paste-tray-head">
        <span>Pasted text</span>
        <button type="button" className="paste-tray-close" onClick={onClose} aria-label="Close pasted text">
          ×
        </button>
      </div>
      <ul className="paste-tray-list">
        {entries.map((e) => {
          const lines = e.text.split("\n");
          const preview = lines.slice(0, PREVIEW_LINES).join("\n").slice(0, PREVIEW_CHARS);
          const state = copied?.id === e.id ? copied.ok : null;
          return (
            <li key={e.id} className="paste-item">
              <div className="paste-item-meta">
                <span className="paste-item-id">#{e.id}</span>
                <span>{lines.length} lines</span>
                {!e.inMessage && <span className="paste-item-removed">not in message</span>}
                <span className="paste-item-actions">
                  <button type="button" onClick={() => copy(e)}>
                    {state === null ? "Copy" : state ? "Copied" : "Copy failed"}
                  </button>
                  {!e.inMessage && (
                    <button type="button" onClick={() => onInsert(e.id)}>
                      Insert
                    </button>
                  )}
                </span>
              </div>
              <pre className="paste-item-text">{preview}</pre>
            </li>
          );
        })}
      </ul>
    </div>
  );
}
