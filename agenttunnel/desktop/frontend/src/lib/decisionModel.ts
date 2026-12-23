// Picking the decision model the daemon serves: matching a saved Hugging Face
// spec against the presets the daemon offers, without mistaking a custom spec
// for the default.

import type { AutopilotDecisionModelView } from "./appTypes";

export type DecisionModelOption = {
  value: string;
  label: string;
  hint?: string;
};

export type DecisionModelSelection = {
  /** The preset being served, or undefined for a custom spec. */
  selected?: AutopilotDecisionModelView;
  /** Presets plus a synthetic entry for a custom spec, so the value is shown. */
  options: DecisionModelOption[];
  /** The card's one-line description of the served model. */
  label: string;
};

// Only a daemon with no catalog falls back to this string.
const DEFAULT_MODEL_LABEL = "d1 2B · Q4_K_M · 1.3 GB";

export function decisionModelSelection(
  models: AutopilotDecisionModelView[],
  serveModel: string,
): DecisionModelSelection {
  const selected = serveModel
    ? models.find((m) => m.spec === serveModel)
    : models[0];
  const options: DecisionModelOption[] = models.map((m) => ({
    value: m.spec,
    label: `${m.label} · ${m.size}`,
    hint: m.note,
  }));
  if (serveModel && !selected) {
    options.unshift({ value: serveModel, label: serveModel });
  }
  const label = selected
    ? `${selected.label} · ${selected.size}`
    : serveModel || DEFAULT_MODEL_LABEL;
  return { selected, options, label };
}

// The model change from the dropdown: while the daemon is serving, the name
// sent to it follows the picked preset; an external server keeps its own.
export function pickServeModel(
  models: AutopilotDecisionModelView[],
  spec: string,
  serving: boolean,
): { serveModel: string; decisionModel?: string } {
  const picked = models.find((m) => m.spec === spec);
  return {
    serveModel: spec,
    ...(serving && picked ? { decisionModel: picked.model } : {}),
  };
}

// The matching decision-model name for a preset about to be deployed. A
// custom spec has no preset name, so the existing name is kept.
export function deployServeModel(
  models: AutopilotDecisionModelView[],
  serveModel: string,
): { decisionModel?: string } {
  const picked = serveModel
    ? models.find((m) => m.spec === serveModel)
    : models[0];
  return picked ? { decisionModel: picked.model } : {};
}
