import { useMemo, useState } from "react";
import type { AutopilotModelView } from "../lib/appTypes";
import { fuzzyScore } from "../lib/fuzzy";
import { modelLabel } from "../lib/modelPicker";
import {
  autopilotRows,
  enabledCount,
  removeAutopilot,
  setAutopilotNote,
  toggleAutopilot,
  type AutopilotRow,
} from "../lib/autopilotModels";

/** Rows rendered at once; a long discovery list stays cheap to draw. */
const VISIBLE_LIMIT = 200;

/**
 * A multi-select of the models Autopilot may pick, in the shape of the
 * composer's ModelPicker: a search over every harness's models, grouped when
 * the search is empty. A row's switch turns a model off without deleting it,
 * so its note survives; the × removes the entry outright. `value` is the whole
 * saved list — settings' or the thread's own — so both scopes share this.
 */
export function AutopilotModelsPicker({
  value,
  onChange,
  models,
  harnessOrder,
}: {
  value: AutopilotModelView[];
  onChange: (next: AutopilotModelView[]) => void;
  models: Record<string, string[]> | null;
  harnessOrder: string[];
}) {
  const [query, setQuery] = useState("");

  const rows = useMemo(
    () => autopilotRows({ value, models, harnessOrder }),
    [value, models, harnessOrder],
  );

  const matches = useMemo(() => {
    const q = query.trim();
    if (!q) return rows;
    const scored: { row: AutopilotRow; score: number }[] = [];
    for (const row of rows) {
      const score = fuzzyScore(q, `${row.harness} ${row.model} ${modelLabel(row.model)}`);
      if (score !== null) scored.push({ row, score });
    }
    scored.sort((a, b) => b.score - a.score || `${a.row.harness}${a.row.model}`.localeCompare(`${b.row.harness}${b.row.model}`));
    return scored.map((r) => r.row);
  }, [rows, query]);

  const shown = matches.slice(0, VISIBLE_LIMIT);
  const grouped = query.trim() === "";
  const groups = useMemo(() => {
    if (!grouped) return [];
    const out: { harness: string; rows: AutopilotRow[] }[] = [];
    for (const row of shown) {
      const last = out[out.length - 1];
      if (last && last.harness === row.harness) last.rows.push(row);
      else out.push({ harness: row.harness, rows: [row] });
    }
    return out;
  }, [grouped, shown]);

  const row = (e: AutopilotRow) => {
    const on = e.saved && !e.disabled;
    const listed = (models?.[e.harness] ?? []).includes(e.model);
    return (
      <div key={`${e.harness}/${e.model || "default"}`} className={`amp-row amp-ap${on ? " on" : ""}`}>
        <label className="amp-ap-switch">
          <input
            type="checkbox"
            checked={on}
            onChange={() => onChange(toggleAutopilot(value, e.harness, e.model))}
            aria-label={`${on ? "Turn off" : "Turn on"} ${e.harness} ${e.model || "default"}`}
          />
          <span className="amp-switch" aria-hidden="true" />
        </label>
        <span className="amp-model">{e.model ? modelLabel(e.model) : `${e.harness} default`}</span>
        {e.saved && !listed && <span className="amp-harness">saved — not in model list</span>}
        {!grouped && !e.saved && <span className="amp-harness">{e.harness}</span>}
        {e.saved && on && (
          <input
            className="amp-ap-note"
            value={e.note ?? ""}
            onChange={(ev) => onChange(setAutopilotNote(value, e.harness, e.model, ev.target.value))}
            placeholder="good for…"
            aria-label={`What ${e.harness} ${e.model || "default"} is good for`}
          />
        )}
        {e.saved && (
          <button
            type="button"
            className="amp-ap-remove sm"
            onClick={() => onChange(removeAutopilot(value, e.harness, e.model))}
            aria-label={`Remove ${e.harness} ${e.model || "default"}`}
            title="Remove this entry, note and all"
          >
            ✕
          </button>
        )}
      </div>
    );
  };

  return (
    <div className="amp">
      <div className="amp-head">
        <span className="amp-count">{enabledCount(value)} on</span>
      </div>
      <input
        className="amp-search"
        value={query}
        onChange={(e) => setQuery(e.target.value)}
        placeholder="Search models…"
        aria-label="Search Autopilot models"
      />
      {rows.length === 0 ? (
        <p className="hint amp-empty">No models yet. Add a model from a harness picker in Settings; it appears here.</p>
      ) : matches.length === 0 ? (
        <p className="hint amp-empty">No models match “{query.trim()}”.</p>
      ) : (
        <div className="amp-list" role="group" aria-label="Autopilot models">
          {grouped
            ? groups.map((group) => (
                <div key={group.harness} className="amp-group">
                  <div className="amp-group-head">{group.harness}</div>
                  {group.rows.map(row)}
                </div>
              ))
            : shown.map(row)}
        </div>
      )}
      {matches.length > shown.length && (
        <p className="hint amp-more">
          Showing {shown.length} of {matches.length}. Refine the search to see more.
        </p>
      )}
    </div>
  );
}
