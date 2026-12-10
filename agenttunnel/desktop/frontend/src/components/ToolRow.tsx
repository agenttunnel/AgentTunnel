import { memo, useCallback, useMemo, useState } from "react";
import { ToolCard, cardOpenByDefault, sameToolLine, type ToolLine } from "./ToolCard";
import { summarizeStep, type StepKind } from "../lib/toolSteps";

/** Newest calls an open step renders; older ones mount on request. */
const STEP_WINDOW = 40;

const ICON: Record<StepKind, string> = { read: "→", search: "→", command: "$", edit: "±", other: "→" };

type Props = {
  /** One call (a lone card) or a run of calls (a step), oldest first. */
  lines: ToolLine[];
  /** The run's kind. Null for a lone card, which has no step kind. */
  kind: StepKind | null;
  /** The agent has stopped, so a call still marked running never finished. */
  stopped: boolean;
  /** A step's default openness: a call is running, or the step is the log's
   *  trailing row while its agent runs. Ignored for a lone card. */
  live: boolean;
};

/** One row of a log: a lone tool call renders as its card, and a run of
 *  calls as a step, a one-line summary that expands in place to the cards.
 *  The row keeps its state across both shapes, so a card the user opened is
 *  still open once a second call turns it into a step. */
function ToolRowView({ lines, kind, stopped, live }: Props) {
  const [userOpen, setUserOpen] = useState<boolean | null>(null);
  // Per-call overrides, keyed by tool id. Only calls the user toggled appear.
  const [cardOpen, setCardOpen] = useState<Record<string, boolean>>({});
  const [shown, setShown] = useState(STEP_WINDOW);
  const toggleCard = useCallback((id: string, next: boolean) => {
    setCardOpen((s) => ({ ...s, [id]: next }));
  }, []);
  const isOpen = (l: ToolLine) => cardOpen[l.tool!.id] ?? cardOpenByDefault(l, stopped);
  const summary = useMemo(
    () => (lines.length > 1 ? summarizeStep(kind ?? "other", lines, stopped) : null),
    [kind, lines, stopped],
  );

  if (summary === null) {
    const l = lines[0];
    return <ToolCard line={l} stopped={stopped} open={isOpen(l)} onToggle={toggleCard} />;
  }

  // A user's choice wins. Until then a step is open while live, or while one
  // of its cards is open, so a card the user opened never folds away.
  const open = userOpen ?? (live || Object.values(cardOpen).some(Boolean));
  // Glyph and state come from the calls, not from `live`: a step whose calls
  // are all done shows done even while its agent is still thinking.
  const running = !stopped && lines.some((l) => l.tool?.status === "running");
  const glyph = running ? "●" : summary.failed > 0 ? "✕" : summary.stopped > 0 ? "■" : "✓";
  const state = summary.failed > 0 ? "failed" : running ? "running" : "";
  const hidden = open ? Math.max(0, lines.length - shown) : 0;

  return (
    <div className={`tool-card tool-step ${state}`}>
      <div
        className="tool-head"
        role="button"
        tabIndex={0}
        aria-expanded={open}
        title={summary.text}
        onClick={() => setUserOpen(!open)}
        onKeyDown={(e) => {
          if (e.target !== e.currentTarget) return;
          if (e.key === "Enter" || e.key === " ") {
            e.preventDefault();
            setUserOpen(!open);
          }
        }}
      >
        <span className="tool-glyph" aria-hidden="true">
          {glyph}
        </span>
        <span className="tool-icon" aria-hidden="true">
          {ICON[kind ?? "other"]}
        </span>
        <span className="tool-summary">{summary.text}</span>
        <span className="tool-caret" aria-hidden="true">
          {open ? "▾" : "▸"}
        </span>
      </div>
      {open && (
        // Any click inside a step means the user is reading it: it stays open.
        <div className="tool-step-body" onClick={() => setUserOpen(true)}>
          {hidden > 0 && (
            <button type="button" className="tool-more" onClick={() => setShown((n) => n + STEP_WINDOW)}>
              Show {Math.min(hidden, STEP_WINDOW)} earlier
            </button>
          )}
          {lines.slice(hidden).map((l) => (
            <ToolCard key={l.tool!.id} line={l} stopped={stopped} open={isOpen(l)} onToggle={toggleCard} />
          ))}
        </div>
      )}
    </div>
  );
}

/** Memoized on its calls' content, so a streamed chunk or a refetched log
 *  leaves a settled row alone. */
function sameRow(a: Props, b: Props): boolean {
  if (a.kind !== b.kind || a.stopped !== b.stopped || a.live !== b.live) return false;
  if (a.lines.length !== b.lines.length) return false;
  for (let i = 0; i < a.lines.length; i++) {
    const x = a.lines[i];
    const y = b.lines[i];
    if (x !== y && !sameToolLine(x, y)) return false;
  }
  return true;
}

export const ToolRow = memo(ToolRowView, sameRow);
