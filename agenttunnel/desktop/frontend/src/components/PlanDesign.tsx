import { lazy, Suspense, useMemo, useState } from "react";
import type { ThreadState } from "../App";
import { addDiagram, DIAGRAM_KINDS, diagramsOf, replaceDiagram, type Diagram } from "../lib/diagrams";
import { useEscapeClose } from "../lib/escape";
import type { Rpc } from "../lib/rpc";
import { Markdown, MermaidDiagram } from "./Markdown";

// Excalidraw is large: the canvas loads when a diagram is first drawn, not with the board.
const DiagramCanvas = lazy(() => import("./DiagramCanvas").then((m) => ({ default: m.DiagramCanvas })));

export type PlanDesignProps = {
  rpc: Rpc;
  thread: ThreadState;
  /** The planner is revising: the plan is about to be replaced, so edits wait. */
  working: boolean;
  /** Sends a turn to the planner. */
  onSend: (text: string) => void;
  onError: (message: string) => void;
};

/** What one diagram card has open: its editor or its ask box. */
export type CardOpen = { kind: "edit"; draft: string } | { kind: "ask"; text: string };
/** What the board has open: one card's editor or ask box, or the new-diagram form. */
type Open = (CardOpen & { index: number }) | { kind: "add"; id: string; text: string } | null;

/**
 * A plan thread's design board. The plan's diagrams are the architecture: each
 * can be redrawn by hand (mermaid source with a live preview, saved back into
 * the plan the next turn revises) or handed to the planner with a request.
 * The Document view shows the whole plan.
 */
export function PlanDesign({ rpc, thread, working, onSend, onError }: PlanDesignProps) {
  const plan = thread.shared?.plan ?? "";
  const diagrams = useMemo(() => diagramsOf(plan), [plan]);
  const [view, setView] = useState<"board" | "document">("board");
  const [open, setOpen] = useState<Open>(null);
  const [saving, setSaving] = useState(false);
  const [exporting, setExporting] = useState(false);
  // The diagram being drawn, with the plan it was read from: the save rewrites that plan.
  const [drawing, setDrawing] = useState<{ diagram: Diagram; plan: string } | null>(null);
  const edited = thread.sharedAuthors?.plan === "user";

  const persist = (next: string) => rpc.call("plan.save", { threadId: thread.id, plan: next });

  // The export code (the HTML renderer and mermaid) loads on the first export.
  const exportAs = async (format: "md" | "html") => {
    setExporting(true);
    try {
      const { designFileName, designTitle, exportDesignHtml } = await import("../lib/designExport");
      const { saveTextFile } = await import("../lib/saveFile");
      const name = designFileName(plan, thread.title, format);
      if (format === "md") {
        await saveTextFile(name, plan, "text/markdown");
      } else {
        await saveTextFile(name, await exportDesignHtml(plan, designTitle(plan, thread.title)), "text/html");
      }
    } catch (e) {
      onError(e instanceof Error ? e.message : String(e));
    } finally {
      setExporting(false);
    }
  };

  const save = async (next: string) => {
    setSaving(true);
    try {
      await persist(next);
      setOpen(null);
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

  if (!plan) {
    return (
      <div className="design">
        <div className="design-empty">
          <h2>No design yet</h2>
          <p>
            Describe what you want to build in the chat. The planner reads the repository and drafts a plan with its
            architecture drawn as diagrams: components, flows, data and states. They appear here to edit by hand or with
            the planner.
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
            {edited && " · edited by you, the planner revises from your version"}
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
                onClick={() => setView(v)}
              >
                {v === "board" ? "Diagrams" : "Document"}
              </button>
            ))}
          </div>
          <div className="design-export" role="group" aria-label="Export design">
            <span>Export</span>
            <button type="button" className="ghost sm" disabled={exporting} onClick={() => void exportAs("md")}>
              Markdown
            </button>
            <button type="button" className="ghost sm" disabled={exporting} onClick={() => void exportAs("html")}>
              HTML
            </button>
          </div>
        </div>
      </header>
      {working && <p className="design-note">The planner is revising the plan. Editing unlocks when it finishes.</p>}

      {view === "document" ? (
        <div className="design-doc">
          <Markdown text={plan} />
        </div>
      ) : (
        <div className="design-board">
          {diagrams.map((d, i) => (
            <DiagramCard
              key={`${i}:${d.title}`}
              diagram={d}
              open={open && "index" in open && open.index === i ? open : null}
              locked={working || saving}
              onOpen={(o) => setOpen(o && { ...o, index: i })}
              onDraw={() => setDrawing({ diagram: d, plan })}
              onSave={(source) => void save(replaceDiagram(plan, d, source))}
              onAsk={(text) =>
                ask(
                  `Revise the "${d.title}" diagram in the plan: ${text}\n\nKeep the other diagrams and the steps consistent with the change.`,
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
                        `Add a ${label} diagram to the plan's Architecture section${what ? `: ${what}` : ""}. Keep the steps consistent with it.`,
                      );
                    }}
                  >
                    Ask the planner
                  </button>
                  <button
                    type="button"
                    className="sm"
                    disabled={working || saving}
                    onClick={() => {
                      const kind = DIAGRAM_KINDS.find((k) => k.id === open.id)!;
                      void save(addDiagram(plan, open.text.trim().split("\n")[0] || kind.label, kind.template));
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
            await persist(replaceDiagram(drawing.plan, drawing.diagram, source));
            setDrawing(null);
          }}
        />
      )}
    </div>
  );
}

/** The canvas over the board. Escape closes it; a click outside does not, so a drawing is not lost by accident. */
export function DrawSheet(props: { source: string; onSave(source: string): Promise<void>; onClose(): void }) {
  useEscapeClose(props.onClose);
  return (
    <div className="overlay">
      <div className="diagram-sheet">
        <Suspense fallback={<div className="dg-empty">Loading canvas…</div>}>
          <DiagramCanvas {...props} />
        </Suspense>
      </div>
    </div>
  );
}

export function DiagramCard({
  diagram,
  open,
  locked,
  onOpen,
  onDraw,
  onSave,
  onAsk,
  labels = { ask: "Ask planner", save: "Save to plan" },
}: {
  diagram: Diagram;
  open: CardOpen | null;
  locked: boolean;
  onOpen: (o: CardOpen | null) => void;
  onDraw: () => void;
  onSave: (source: string) => void;
  onAsk: (text: string) => void;
  /** Button labels: the planner's board says plan, the designer's says design. */
  labels?: { ask: string; save: string };
}) {
  const kind = diagram.source.trimStart().split(/\s/, 1)[0];
  return (
    <article className={`dg-card${open?.kind === "edit" ? " editing" : ""}`}>
      <header>
        <h3>{diagram.title}</h3>
        <span className="dg-kind">{kind}</span>
        <span className="dg-actions">
          <button
            type="button"
            className="ghost sm"
            disabled={locked}
            onClick={() => onOpen(open?.kind === "edit" ? null : { kind: "edit", draft: diagram.source })}
          >
            Edit
          </button>
          <button type="button" className="ghost sm" disabled={locked} onClick={onDraw}>
            Draw
          </button>
          <button
            type="button"
            className="ghost sm"
            disabled={locked}
            onClick={() => onOpen(open?.kind === "ask" ? null : { kind: "ask", text: "" })}
          >
            {labels.ask}
          </button>
        </span>
      </header>
      {open?.kind === "edit" ? (
        <div className="dg-edit">
          <textarea
            autoFocus
            spellCheck={false}
            value={open.draft}
            onChange={(e) => onOpen({ kind: "edit", draft: e.target.value })}
            aria-label={`Mermaid source of ${diagram.title}`}
          />
          <div className="dg-figure">
            <MermaidDiagram source={open.draft} />
          </div>
          <footer>
            <button type="button" className="ghost sm" onClick={() => onOpen(null)}>
              Cancel
            </button>
            <button
              type="button"
              className="primary sm"
              disabled={locked || !open.draft.trim() || open.draft === diagram.source}
              onClick={() => onSave(open.draft)}
            >
              {labels.save}
            </button>
          </footer>
        </div>
      ) : (
        <div className="dg-figure">
          <MermaidDiagram source={diagram.source} />
        </div>
      )}
      {open?.kind === "ask" && (
        <form
          className="dg-form"
          onSubmit={(e) => {
            e.preventDefault();
            if (open.text.trim()) onAsk(open.text.trim());
          }}
        >
          <textarea
            autoFocus
            rows={2}
            value={open.text}
            onChange={(e) => onOpen({ kind: "ask", text: e.target.value })}
            onKeyDown={(e) => {
              if (e.key === "Enter" && !e.shiftKey && !e.nativeEvent.isComposing) {
                e.preventDefault();
                if (open.text.trim()) onAsk(open.text.trim());
              }
            }}
            placeholder="What should change? e.g. split the API into read and write services"
          />
          <div>
            <button type="submit" className="primary sm" disabled={locked || !open.text.trim()}>
              Ask
            </button>
          </div>
        </form>
      )}
    </article>
  );
}
