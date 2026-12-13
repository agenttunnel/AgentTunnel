// What the composer's model picker lists and how it names things: pure data, no
// React. A model of "" is the harness's own default.

export type ModelRef = { harness: string; model: string };

/** "claude-opus-5-5" reads "Claude Opus 5.5"; any other id is shown as is. */
export function modelLabel(model: string): string {
  if (!model) return "Default model";
  const m = /^claude-([a-z]+)-(\d+)(?:-(\d{1,2}))?(?:-\d{8})?$/.exec(model);
  if (!m) return model;
  const [, family, major, minor] = m;
  const version = minor ? `${major}.${minor}` : major;
  return `Claude ${family[0].toUpperCase()}${family.slice(1)} ${version}`;
}

export function levelLabel(level: string): string {
  if (!level) return "Default";
  if (level === "xhigh") return "Extra High";
  return level[0].toUpperCase() + level.slice(1);
}

export const modelKey = (r: ModelRef): string => `${r.harness}:${r.model}`;

/** Favorites are stored as a JSON list of "harness:model". A model id may
 * contain ":" itself, so only the first one splits. */
export function parseFavorites(raw: string | null): ModelRef[] {
  if (!raw) return [];
  try {
    const list: unknown = JSON.parse(raw);
    if (!Array.isArray(list)) return [];
    return list.flatMap((k) => {
      if (typeof k !== "string") return [];
      const at = k.indexOf(":");
      return at > 0 ? [{ harness: k.slice(0, at), model: k.slice(at + 1) }] : [];
    });
  } catch {
    return [];
  }
}

export function toggleFavorite(list: ModelRef[], ref: ModelRef): ModelRef[] {
  const key = modelKey(ref);
  const rest = list.filter((r) => modelKey(r) !== key);
  return rest.length === list.length ? [...list, ref] : rest;
}

export const FAVORITES_TAB = "favorites";

export type PickerQuery = {
  /** The rail selection: FAVORITES_TAB or a harness. */
  tab: string;
  query: string;
  harnesses: string[];
  models: Record<string, string[]>;
  favorites: ModelRef[];
  /** The runtime the thread is on, listed even if its model is not in models. */
  current: ModelRef | null;
};

function harnessRows(q: PickerQuery, harness: string): ModelRef[] {
  const list = q.models[harness] ?? [];
  const current = q.current?.harness === harness ? q.current.model : "";
  const merged = current && !list.includes(current) ? [current, ...list] : list;
  return ["", ...merged].map((model) => ({ harness, model }));
}

/** The rows under the search box. A search spans every harness; without one the
 * rail decides. */
export function pickerRows(q: PickerQuery): ModelRef[] {
  const words = q.query.trim().toLowerCase().split(/\s+/).filter(Boolean);
  if (words.length > 0) {
    return q.harnesses
      .flatMap((h) => harnessRows(q, h))
      .filter((r) => {
        const text = `${r.harness} ${r.model} ${modelLabel(r.model)}`.toLowerCase();
        return words.every((w) => text.includes(w));
      });
  }
  if (q.tab === FAVORITES_TAB) return q.favorites.filter((r) => q.harnesses.includes(r.harness));
  return harnessRows(q, q.tab);
}
