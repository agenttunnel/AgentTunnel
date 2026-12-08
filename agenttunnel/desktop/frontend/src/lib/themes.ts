// Appearance themes. The stylesheet owns the actual tokens; this module names
// them, supplies the swatches the settings sheet shows, and remembers the
// choice. The choice is saved through the prefs store, so the desktop app and
// every web UI of one daemon show the same theme.

import { getPref, onPrefsChanged, setPref } from "./prefs";

export type ThemeId =
  | "warp"
  | "matte-black"
  | "t3-chat"
  | "nord"
  | "rose-pine"
  | "tokyo-night"
  | "gruvbox-dark"
  | "dracula"
  | "solarized-light"
  | "catppuccin-latte";

export type Theme = {
  id: ThemeId;
  name: string;
  note: string;
  /** The window chrome color (index.html's meta theme-color). */
  chrome: string;
  /** Three colors for the settings swatch, background first. */
  swatches: [string, string, string];
};

export const THEMES: Theme[] = [
  {
    id: "warp",
    name: "Warp",
    note: "Cool near-black with a cyan edge.",
    chrome: "#0b0d12",
    swatches: ["#0b0d12", "#1a1e27", "#19c3c8"],
  },
  {
    id: "matte-black",
    name: "Matte Black",
    note: "Pure neutral black, bone-white accent.",
    chrome: "#0a0a0a",
    swatches: ["#0a0a0a", "#1c1c1c", "#d9d6cf"],
  },
  {
    id: "t3-chat",
    name: "T3 Chat",
    note: "Deep plum and hot pink.",
    chrome: "#221d27",
    swatches: ["#221d27", "#362d3d", "#db2777"],
  },
  {
    id: "nord",
    name: "Nord",
    note: "Arctic blue-grey and frost.",
    chrome: "#2e3440",
    swatches: ["#2e3440", "#434c5e", "#88c0d0"],
  },
  {
    id: "rose-pine",
    name: "Rosé Pine",
    note: "Muted rose, iris, and gold.",
    chrome: "#191724",
    swatches: ["#191724", "#26233a", "#ebbcba"],
  },
  {
    id: "tokyo-night",
    name: "Tokyo Night",
    note: "Indigo night with neon blue.",
    chrome: "#1a1b26",
    swatches: ["#1a1b26", "#2f344d", "#7aa2f7"],
  },
  {
    id: "gruvbox-dark",
    name: "Gruvbox Dark",
    note: "Retro warm browns, faded blue.",
    chrome: "#282828",
    swatches: ["#282828", "#3c3836", "#83a598"],
  },
  {
    id: "dracula",
    name: "Dracula",
    note: "Slate purple with vivid pink.",
    chrome: "#282a36",
    swatches: ["#282a36", "#44475a", "#ff79c6"],
  },
  {
    id: "solarized-light",
    name: "Solarized Light",
    note: "Warm paper with a blue accent.",
    chrome: "#fdf6e3",
    swatches: ["#fdf6e3", "#eee8d5", "#1b6aa8"],
  },
  {
    id: "catppuccin-latte",
    name: "Catppuccin Latte",
    note: "Soft pastel daylight, blue accent.",
    chrome: "#eff1f5",
    swatches: ["#eff1f5", "#ccd0da", "#1656d6"],
  },
];

export const DEFAULT_THEME: ThemeId = "warp";

const STORAGE_KEY = "at.theme";

function findTheme(id: string | null | undefined): Theme | undefined {
  return THEMES.find((t) => t.id === id);
}

export function loadTheme(): ThemeId {
  return findTheme(getPref(STORAGE_KEY))?.id ?? DEFAULT_THEME;
}

/** Paints a theme on the document without saving it. Used for the saved theme
 * at startup and for one another client saved. */
export function paintTheme(id: ThemeId): Theme {
  const theme = findTheme(id) ?? findTheme(DEFAULT_THEME)!;
  document.documentElement.dataset.theme = theme.id;
  const meta = document.querySelector('meta[name="theme-color"]');
  meta?.setAttribute("content", theme.chrome);
  return theme;
}

/** Apply a theme to the document and save it, so every client of the daemon
 * shows it. */
export function applyTheme(id: ThemeId): void {
  setPref(STORAGE_KEY, paintTheme(id).id);
}

/** onRemoteTheme calls back when another client saves a theme. */
export function onRemoteTheme(fn: (id: ThemeId) => void): () => void {
  return onPrefsChanged((keys) => {
    if (keys.includes(STORAGE_KEY)) fn(loadTheme());
  });
}
