import { memo, useEffect, useMemo, useRef, useState } from "react";
import type { DiffFileLike, DiffLineLike } from "./DiffView";
import type { Finding } from "../lib/reviewFindings";

/** Rows past this many are held back until asked for: one file is drawn at a
 * time, and a generated file can run to tens of thousands of lines. */
const ROW_CAP = 1500;

type Row = { line: DiffLineLike; i: number };

/** The changed file as the review desk prints it: numbered lines, added lines
 * highlighted, removed lines struck through the margin, and the reviewer's
 * findings pinned under the lines they are about. */
export const ReviewDiff = memo(function ReviewDiff({
  file,
  notes,
  focus,
  onNote,
}: {
  file: DiffFileLike;
  /** Findings about this file, any line. */
  notes: Finding[];
  /** A line to bring into view, bumped by `nonce` so the same line can be asked twice. */
  focus: { line: number; nonce: number } | null;
  onNote: (key: string) => void;
}) {
  const rows = useMemo<Row[]>(
    () =>
      (file.lines ?? []).flatMap((line, i) => (line.kind === "meta" ? [] : [{ line, i }])),
    [file],
  );
  const [limit, setLimit] = useState(ROW_CAP);
  const root = useRef<HTMLDivElement>(null);

  // The notes sit under their line; a note with no matching line (the file as a
  // whole, or a line the diff does not show) is listed above the code instead.
  const { byLine, loose } = useMemo(() => {
    const shown = new Set(rows.filter((r) => r.line.kind !== "delete" && r.line.new).map((r) => r.line.new));
    const byLine = new Map<number, Finding[]>();
    const loose: Finding[] = [];
    for (const n of notes) {
      if (n.line && shown.has(n.line)) byLine.set(n.line, [...(byLine.get(n.line) ?? []), n]);
      else loose.push(n);
    }
    return { byLine, loose };
  }, [rows, notes]);

  useEffect(() => {
    if (!focus) return;
    const at = rows.findIndex((r) => r.line.kind !== "delete" && r.line.new === focus.line);
    if (at >= limit) setLimit(rows.length);
    // The row exists once the limit has grown; look for it after this render.
    const id = requestAnimationFrame(() =>
      root.current?.querySelector(`[data-new="${focus.line}"]`)?.scrollIntoView({ block: "center" }),
    );
    return () => cancelAnimationFrame(id);
  }, [focus?.nonce]);

  if (rows.length === 0) {
    return <div className="rv-empty">No textual changes in this file (binary, rename or mode change).</div>;
  }
  const visible = rows.slice(0, limit);

  return (
    <div className="rv-code" ref={root}>
      {loose.length > 0 && (
        <div className="rv-loose">
          {loose.map((n) => (
            <Note key={n.key} n={n} onNote={onNote} />
          ))}
        </div>
      )}
      {visible.map(({ line, i }) => {
        if (line.kind === "hunk") {
          return (
            <div key={i} className="rv-hunk">
              {line.text}
            </div>
          );
        }
        const marks = line.kind !== "delete" && line.new ? byLine.get(line.new) : undefined;
        return (
          <div key={i}>
            <div
              className={`rv-ln ${line.kind}${marks ? " flagged" : ""}`}
              data-new={line.kind !== "delete" ? line.new : undefined}
            >
              <span className="rv-no">{line.old || ""}</span>
              <span className="rv-no">{line.new || ""}</span>
              <span className="rv-sign">{line.kind === "add" ? "+" : line.kind === "delete" ? "−" : ""}</span>
              <code>{line.text || " "}</code>
            </div>
            {marks?.map((n) => <Note key={n.key} n={n} onNote={onNote} />)}
          </div>
        );
      })}
      {rows.length > limit && (
        <button type="button" className="rv-more" onClick={() => setLimit(rows.length)}>
          Show the remaining {rows.length - limit} lines
        </button>
      )}
    </div>
  );
});

/** A finding pinned to the diff: severity and title, with the reasoning below. */
function Note({ n, onNote }: { n: Finding; onNote: (key: string) => void }) {
  return (
    <button type="button" className={`rv-note sev-${n.severity}`} onClick={() => onNote(n.key)}>
      <span className="rv-sev">{n.severity}</span>
      <span className="rv-note-body">
        <strong>{n.title}</strong>
        {n.detail && <span>{n.detail}</span>}
      </span>
    </button>
  );
}
