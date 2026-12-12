import { PANEL_BOUNDS, clampWidth } from "../components/PanelSplit";
import { ASIDE_META, type AsideTabId } from "./commands";
import type { ThreadView } from "./appTypes";
import { getPref } from "./prefs";
import { WORKTREE_SCAN_KEY } from "./appConstants";

/** Aside panel tabs: agents + usage are pinned; the rest are addable.
 * (The team graph, the file editor, and the shared context live as center tabs
 * beside Chat and Review. See `tab`.) */
export const ASIDE_PINNED: AsideTabId[] = ["agents", "usage"];

export function loadThreadView(): ThreadView {
  const saved = getPref("at.threadView");
  if (saved === "board" || saved === "prs") return saved;
  return "list";
}

/** When the daily worktree scan last completed, or 0 when it never has. */
export function loadWorktreeScanAt(): number {
  try {
    const at = Number(window.localStorage.getItem(WORKTREE_SCAN_KEY));
    return Number.isFinite(at) && at > 0 ? at : 0;
  } catch {
    /* private mode: scan once per launch */
  }
  return 0;
}

export function saveWorktreeScanAt(at: number) {
  try {
    window.localStorage.setItem(WORKTREE_SCAN_KEY, String(at));
  } catch {
    /* private mode: the next launch scans again */
  }
}

/** The activity log box is shown unless the viewer collapsed it; the choice persists. */
export function loadLogsOpen(): boolean {
  return getPref("at.logsOpen") !== "false";
}

/** Projects opened as tabs, remembered across restarts. */
export function loadOpenProjects(): string[] {
  try {
    const raw = getPref("at.openProjects");
    if (raw) {
      const ids = JSON.parse(raw) as unknown;
      if (Array.isArray(ids)) return ids.filter((id): id is string => typeof id === "string");
    }
  } catch {
    /* corrupt: start with no tabs */
  }
  return [];
}

export function loadAsideTabs(): AsideTabId[] {
  try {
    const raw = getPref("at.asideTabs");
    if (raw) {
      const ids = (JSON.parse(raw) as string[]).filter((id): id is AsideTabId => id in ASIDE_META);
      for (const p of ASIDE_PINNED) if (!ids.includes(p)) ids.unshift(p);
      if (ids.length > 0) return ids;
    }
  } catch {
    /* corrupt: fall through to defaults */
  }
  return [...ASIDE_PINNED];
}

export type PanelLayout = {
  sidebarW: number;
  sidebarOpen: boolean;
};

/** Panel sizes and collapsed state persist per viewer; a corrupt entry falls back. */
export function loadLayout(): PanelLayout {
  const { sidebar } = PANEL_BOUNDS;
  const fallback: PanelLayout = {
    sidebarW: sidebar.def,
    sidebarOpen: true,
  };
  try {
    const raw = getPref("at.layout");
    if (!raw) return fallback;
    const v = JSON.parse(raw) as Partial<PanelLayout>;
    const width = (n: unknown, b: { min: number; max: number; def: number }) =>
      typeof n === "number" && Number.isFinite(n) ? clampWidth(n, b.min, b.max) : b.def;
    return {
      sidebarW: width(v.sidebarW, sidebar),
      sidebarOpen: v.sidebarOpen !== false,
    };
  } catch {
    return fallback;
  }
}
