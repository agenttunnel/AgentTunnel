// What the Autopilot model picker lists and how the user's selection changes:
// pure data, no React. An entry is one model Autopilot may pick — a model of ""
// is the harness's own default — and `disabled` is the switch the user turns
// without deleting the entry, so its note survives being switched back on.

import type { AutopilotModelView } from "./appTypes";

export type AutopilotRow = {
  harness: string;
  model: string;
  note?: string;
  /** Off is a switch, not a removal: the entry stays with its note. */
  disabled: boolean;
  /** In the saved list, as opposed to only discovered. */
  saved: boolean;
};

/** The harnesses worth showing, in the environment's order. */
function harnesses(value: AutopilotModelView[], models: Record<string, string[]> | null, order: string[]): string[] {
  const out = [...order];
  for (const h of [...Object.keys(models ?? {}), ...value.map((m) => m.harness)]) {
    if (h && !out.includes(h)) out.push(h);
  }
  return out;
}

/**
 * Every model the picker offers, wrapped with what the user has saved: the
 * harnesses' discovered models, a default row for each, and the saved entries
 * a harness no longer lists, so unchecking or a missing discovery list cannot
 * silently drop them. One row per harness and model.
 */
export function autopilotRows({
  value,
  models,
  harnessOrder,
}: {
  value: AutopilotModelView[];
  models: Record<string, string[]> | null;
  harnessOrder: string[];
}): AutopilotRow[] {
  const out: AutopilotRow[] = [];
  for (const harness of harnesses(value, models, harnessOrder)) {
    const listed = models?.[harness] ?? [];
    const seen = new Set<string>();
    // The harness's own default is always pickable.
    for (const model of ["", ...listed]) {
      if (seen.has(model)) continue;
      seen.add(model);
      const saved = value.find((m) => m.harness === harness && (m.model ?? "") === model);
      out.push({ harness, model, note: saved?.note, disabled: saved?.disabled ?? false, saved: saved !== undefined });
    }
    for (const m of value) {
      if (m.harness !== harness || seen.has(m.model ?? "")) continue;
      seen.add(m.model ?? "");
      out.push({ harness, model: m.model ?? "", note: m.note, disabled: m.disabled ?? false, saved: true });
    }
  }
  return out;
}

/**
 * Flips one model's switch. Turning a saved model off keeps the entry and its
 * note; turning one on that is not saved yet adds it.
 */
export function toggleAutopilot(
  value: AutopilotModelView[],
  harness: string,
  model: string,
): AutopilotModelView[] {
  const hit = (m: AutopilotModelView) => m.harness === harness && (m.model ?? "") === model;
  if (!value.some(hit)) return [...value, { harness, model }];
  return value.map((m) => (hit(m) ? { ...m, disabled: !m.disabled } : m));
}

/** Rewrites one entry's note, creating the entry when it is not saved yet. */
export function setAutopilotNote(
  value: AutopilotModelView[],
  harness: string,
  model: string,
  note: string,
): AutopilotModelView[] {
  const hit = (m: AutopilotModelView) => m.harness === harness && (m.model ?? "") === model;
  if (!value.some(hit)) return [...value, { harness, model, note }];
  return value.map((m) => (hit(m) ? { ...m, note } : m));
}

/** Removes an entry outright, note and all. */
export function removeAutopilot(
  value: AutopilotModelView[],
  harness: string,
  model: string,
): AutopilotModelView[] {
  return value.filter((m) => !(m.harness === harness && (m.model ?? "") === model));
}

/** How many models Autopilot may pick right now. */
export const enabledCount = (value: AutopilotModelView[]): number =>
  value.filter((m) => !m.disabled).length;
