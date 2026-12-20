import { useMemo, useState } from "react";
import type { ThreadState } from "../lib/appTypes";
import { addDiagram, DIAGRAM_KINDS, diagramsOf, replaceDiagram, type Diagram } from "../lib/diagrams";
import type { Rpc } from "../lib/rpc";
import { CodeEditor } from "./CodeEditor";
import { DesignExport } from "./DesignExport";
import { Markdown } from "./Markdown";
import { type CardOpen, DiagramCard, DrawSheet } from "./PlanDesign";

export type DesignBoardProps = {
  rpc: Rpc;
  thread: ThreadState;
  /** The designers are drawing: the design is about to be replaced, so edits wait. */
  working: boolean;
  /** Sends a turn to the designers. */
  onSend: (text: string) => void;
  onError: (message: string) => void;
};

const LABELS = { ask: "Ask designers", save: "Save to design" };

/** What the board has open: one card's editor or ask box, or the new-diagram form. */
type Open = (CardOpen & { index: number }) | { kind: "add"; id: string; text: string } | null;

/**
 * A design thread's board. The designers' mermaid diagrams are the system's
 * architecture: each can be redrawn by hand (saved back into the design the
 * next turn revises) or handed to the designers with a request. The Document
 * view holds the whole design text and can be edited as one.
 */
export function DesignBoard({ rpc, thread, working, onSend, onError }: DesignBoardProps) {
  const design = thread.shared?.design ?? "";
  const diagrams = useMemo(() => diagramsOf(design), [design]);
  const [view, setView] = useState<"board" | "document">("board");
  const [open, setOpen] = useState<Open>(null);
  const [saving, setSaving] = useState(false);
  // The diagram being drawn, with the design it was read from: the save rewrites that text.
  const [drawing, setDrawing] = useState<{ diagram: Diagram; design: string } | null>(null);
  // The Document view's draft while editing the whole text; null when not editing.
  const [docDraft, setDocDraft] = useState<string | null>(null);
  const edited = thread.sharedAuthors?.design === "user";

  const persist = (next: string) => rpc.call("design.save", { threadId: thread.id, design: next });

  const save = async (next: string) => {
    setSaving(true);
    try {
      await persist(next);
      setOpen(null);
      setDocDraft(null);
    } catch (e) {
      onError(e instanceof Error ? e.message : String(e));
    } finally {
      setSaving(false);
    }
  };

  const ask = (text: string) => {
    onSend(text);
    setOpen(null);
  };

  // Mod-s from the document editor: the save button's rules, on one key.
  const saveDoc = () => {
    if (docDraft !== null && !working && !saving && docDraft !== design && docDraft.trim()) void save(docDraft);
  };

  if (!design) {
    return (
      <div className="design">
        <div className="design-empty">
          <h2>No design yet</h2>
          <p>
            Describe the system you want to build in the chat. The designers read the repository and draw its
            architecture as diagrams: components, flows, data and states. They appear here to redraw by hand or to
            change with the designers.
          </p>
        </div>
      </div>
    );
  }

  return (
    <div className="design">
      <header className="design-head">
        <div>
          <h2>Design</h2>
          <p>
            {diagrams.length} {diagrams.length === 1 ? "diagram" : "diagrams"}
            {edited && " · edited by you, the designers revise from your version"}
          </p>
        </div>
        <div className="design-tools">
          <div className="design-views" role="tablist" aria-label="Design view">
            {(["board", "document"] as const).map((v) => (
              <button
                key={v}
                type="button"
                role="tab"
                aria-selected={view === v}
                className={`sm${view === v ? " on" : ""}`}
                onClick={() => {
                  setView(v);
                  setDocDraft(null);
                }}
              >
                {v === "board" ? "Diagrams" : "Document"}
              </button>
            ))}
          </div>
          <DesignExport text={design} threadTitle={thread.title} onError={onError} />
        </div>
      </header>
      {working && <p className="design-note">The designers are revising the design. Editing unlocks when it finishes.</p>}

      {view === "document" ? (
        <div className="design-doc">
          {docDraft === null ? (
            <>
              <div className="dg-actions">
                <button type="button" className="ghost sm" disabled={working || saving} onClick={() => setDocDraft(design)}>
                  Edit
                </button>
              </div>
              <Markdown text={design} />
            </>
          ) : (
            <div className="dg-doc-edit">
              <CodeEditor initial={design} path="design.md" onChange={setDocDraft} onSave={saveDoc} />
              <footer>
                <button type="button" className="ghost sm" onClick={() => setDocDraft(null)}>
                  Cancel
                </button>
                <button
                  type="button"
                  className="primary sm"
                  disabled={working || saving || !docDraft.trim() || docDraft === design}
                  onClick={() => void save(docDraft)}
                >
                  Save design
                </button>
              </footer>
            </div>
          )}
        </div>
      ) : (
        <div className="design-board">
          {diagrams.map((d, i) => (
            <DiagramCard
              key={`${i}:${d.title}`}
              diagram={d}
              labels={LABELS}
              open={open && "index" in open && open.index === i ? open : null}
              locked={working || saving}
              onOpen={(o) => setOpen(o && { ...o, index: i })}
              onDraw={() => setDrawing({ diagram: d, design })}
              onSave={(source) => void save(replaceDiagram(design, d, source))}
              onAsk={(text) =>
                ask(
                  `Revise the "${d.title}" diagram in the design: ${text}\n\nKeep the other diagrams and the description consistent with the change.`,
                )
              }
            />
          ))}

          <article className="dg-card dg-add">
            <h3>Add a diagram</h3>
            <div className="dg-kinds">
              {DIAGRAM_KINDS.map((k) => (
                <button
                  key={k.id}
                  type="button"
                  className={`sm${open?.kind === "add" && open.id === k.id ? " on" : ""}`}
                  disabled={working}
                  onClick={() => setOpen(open?.kind === "add" && open.id === k.id ? null : { kind: "add", id: k.id, text: "" })}
                >
                  {k.label}
                </button>
              ))}
            </div>
            {open?.kind === "add" && (
              <div className="dg-form">
                <textarea
                  autoFocus
                  rows={2}
                  value={open.text}
                  onChange={(e) => setOpen({ ...open, text: e.target.value })}
                  placeholder="What should it show? (optional for a template)"
                />
                <div>
                  <button
                    type="button"
                    className="primary sm"
                    disabled={working}
                    onClick={() => {
                      const label = DIAGRAM_KINDS.find((k) => k.id === open.id)?.label.toLowerCase();
                      const what = open.text.trim();
                      ask(
                        `Add a ${label} diagram to the design${what ? `: ${what}` : ""}. Keep the description consistent with it.`,
                      );
                    }}
                  >
                    Ask designers
                  </button>
                  <button
                    type="button"
                    className="sm"
                    disabled={working || saving}
                    onClick={() => {
                      const kind = DIAGRAM_KINDS.find((k) => k.id === open.id)!;
                      void save(addDiagram(design, open.text.trim().split("\n")[0] || kind.label, kind.template));
                    }}
                  >
                    Draw it myself
                  </button>
                </div>
              </div>
            )}
          </article>
        </div>
      )}
      {drawing && (
        <DrawSheet
          onClose={() => setDrawing(null)}
          source={drawing.diagram.source}
          onSave={async (source) => {
            // A failed save throws, so the canvas stays open with the error shown.
            await persist(replaceDiagram(drawing.design, drawing.diagram, source));
            setDrawing(null);
          }}
        />
      )}
    </div>
  );
}
