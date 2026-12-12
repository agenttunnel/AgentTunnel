// Saved thread setups: the mode and runtimes of a thread being configured,
// kept per viewer and replayed on a new thread through the same calls the
// setup page makes. The daemon knows nothing about presets — a preset is a
// bundle of its existing thread-set commands, so nothing at the wire changes
// and every step stays reversible in the app's undo.
//
// The export shape is a versioned JSON document, so presets move between
// environments; the CLI's planned templates (docs/cli-plan.md) can adopt the
// same fields when they land.

import { getPref, setPref } from "./prefs";
import type { LeadRuntimeView } from "./appTypes";

/** What the thread carries, as far as presets read it. */
export type PresetThread = {
  soloRuntime?: LeadRuntimeView | null;
  designRuntime?: LeadRuntimeView | null;
  planRuntimes?: LeadRuntimeView[] | null;
  leadRuntimes?: LeadRuntimeView[] | null;
  interview?: boolean | null;
  reviewAgents?: number | null;
};

/** The mode a preset starts a thread in. */
export type PresetMode = "solo" | "plan" | "design" | "team" | "review";

export type ThreadPreset = {
  id: string;
  name: string;
  mode: PresetMode;
  /** The solo or designer runtime, or a review's reviewer runtime. */
  runtime?: LeadRuntimeView | null;
  /** A plan's panel, or a team's lead overrides (only the touched ones are
   * saved: a blank entry inherits its role). */
  runtimes?: LeadRuntimeView[] | null;
  /** A review's parallel readers, when the preset is a review. */
  interview?: number;
  createdAt: string;
};

const PRESETS_KEY = "at.threadPresets";

/** A preset with blank id and a fresh id to save it under. */
export function newPresetId(): string {
  return `preset-${Date.now().toString(36)}-${Math.random().toString(36).slice(2, 8)}`;
}

/** Reads the saved presets; coarse on corruption, as prefs always are. */
export function loadPresets(): ThreadPreset[] {
  try {
    const raw = getPref(PRESETS_KEY);
    if (!raw) return [];
    const list = JSON.parse(raw) as unknown;
    if (!Array.isArray(list)) return [];
    return list.filter(isPreset);
  } catch {
    return [];
  }
}

function isRuntime(v: unknown): v is LeadRuntimeView {
  if (!v || typeof v !== "object") return false;
  const rt = v as Record<string, unknown>;
  return (
    (rt.harness === undefined || typeof rt.harness === "string") &&
    (rt.model === undefined || typeof rt.model === "string") &&
    (rt.variant === undefined || typeof rt.variant === "string")
  );
}

function isPreset(v: unknown): v is ThreadPreset {
  if (!v || typeof v !== "object") return false;
  const p = v as Record<string, unknown>;
  if (typeof p.id !== "string" || typeof p.name !== "string") return false;
  if (!["solo", "plan", "design", "team", "review"].includes(String(p.mode))) return false;
  if (p.runtime !== undefined && !isRuntime(p.runtime)) return false;
  if (p.runtimes !== undefined && !(Array.isArray(p.runtimes) && p.runtimes.every(isRuntime))) return false;
  return true;
}

/** Saves the list; a preset replacing one with the same id keeps its place. */
export function savePresets(list: ThreadPreset[]): void {
  list.sort((a, b) => a.name.localeCompare(b.name));
  setPref(PRESETS_KEY, JSON.stringify(list));
}

/** The leads a preset replays: only the ones the user picked a harness or
 * model for. */
export function touchedLeads(runtimes: LeadRuntimeView[] | null | undefined): LeadRuntimeView[] {
  return (runtimes ?? []).filter((rt) => rt.harness || rt.model);
}

/** Reads a thread's setup as a preset, or null when nothing is chosen — a
 * preset of pure defaults saves nothing the wizard does not already. */
export function presetFromThread(name: string, t: PresetThread): ThreadPreset | null {
  const base = { id: newPresetId(), name, createdAt: new Date().toISOString() };
  if (t.designRuntime) return { ...base, mode: "design", runtime: t.designRuntime };
  if (t.planRuntimes?.length) return { ...base, mode: "plan", runtimes: t.planRuntimes };
  if (t.interview && t.soloRuntime) {
    return { ...base, mode: "review", runtime: t.soloRuntime, interview: t.reviewAgents ?? 1 };
  }
  if (t.soloRuntime) return { ...base, mode: "solo", runtime: t.soloRuntime };
  const leads = touchedLeads(t.leadRuntimes);
  if (leads.length > 0) return { ...base, mode: "team", runtimes: leads };
  return null;
}

/** Exported presets: one JSON document, versioned for what may come later. */
export type PresetExport = {
  version: 1;
  exportedAt: string;
  presets: ThreadPreset[];
};

export function exportPresets(list: ThreadPreset[]): string {
  const doc: PresetExport = { version: 1, exportedAt: new Date().toISOString(), presets: list };
  return `${JSON.stringify(doc, null, 2)}\n`;
}

/** Parses a preset export; rejects with the reason when it is not one.
 * Unknown fields survive, missing ones default, so an older export still
 * loads after the shape grows. */
export function parsePresets(text: string): ThreadPreset[] {
  let doc: unknown;
  try {
    doc = JSON.parse(text);
  } catch (e) {
    throw new Error("not a preset file: invalid JSON");
  }
  const raw = (doc ?? {}) as Record<string, unknown>;
  const list = Array.isArray(raw.presets) ? raw.presets : raw;
  if (!Array.isArray(list)) throw new Error("not a preset file: no presets in it");
  const presets = list.filter(isPreset);
  if (presets.length === 0) throw new Error("not a preset file: no usable presets in it");
  return presets;
}

/** Merges imported presets into a list: a saved preset with the same name is
 * replaced, others are added. Returns the new list and the names applied. */
export function mergePresets(list: ThreadPreset[], incoming: ThreadPreset[]): { list: ThreadPreset[]; names: string[] } {
  const names = incoming.map((p) => p.name);
  const kept = list.filter((p) => !names.includes(p.name));
  const ids = new Set(kept.map((p) => p.id));
  const merged = [...kept, ...incoming.map((p) => (ids.has(p.id) ? { ...p, id: newPresetId() } : p))];
  return { list: merged, names };
}
