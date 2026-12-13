// One visual identity per thread type — the design → plan → implement → review
// pipeline the thread list is read through. A mode's hue and its glyph are
// fixed data shared by every surface that shows threads (sidebar row, thread
// card, board badge, pipeline strip), so a type reads the same in each place.
// Pure data, no React. The CSS pairs `mode-{mode}` classes with these.

import { modeOf, type Mode, type PipelineThread } from "./pipeline";

/** The mode's glyph in rows, card heads, and board badges. Distinct shapes so
 * the types read apart even where the hues do not (greyscale, colorblind). */
export const MODE_MARK: Record<Mode, string> = {
  design: "◈",
  plan: "☰",
  implement: "⚒",
  review: "✓",
};

/** The mode's name where a word fits better than a glyph: tooltips, chips. */
export const MODE_LABEL: Record<Mode, string> = {
  design: "Design",
  plan: "Plan",
  implement: "Implement",
  review: "Review",
};

/** The hue-carrying classes for a thread's mode: `mode-identity mode-design`. */
export function modeIdentity(t: PipelineThread): string {
  return `mode-identity mode-${modeOf(t)}`;
}

/** The glyph that marks a thread's mode. */
export function modeMark(t: PipelineThread): string {
  return MODE_MARK[modeOf(t)];
}
