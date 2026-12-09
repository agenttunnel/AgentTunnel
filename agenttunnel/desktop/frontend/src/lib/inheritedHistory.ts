// Undo and redo entries for the inherited context: the guide, log and improvements
// files, and the named rules. Both the aside panel and the page record through
// these, so an edit reverts the same way from either.

import type { HistoryEntry } from "./history";

/** The inherited files the save RPC takes, as the page and panel hold them. */
export type InheritedFields = { guide: string; log: string; improvements: string };

type Call = (method: string, params: object) => Promise<void>;

const FIELDS = ["guide", "log", "improvements"] as const;

/** The fields that differ between two snapshots. `from` holds their old values and
 * `to` their new ones, so a save sends only what changed: an undo never rewrites a
 * file the user did not touch, and agents append to the log mid-turn. */
export function inheritedDiff(before: InheritedFields, after: InheritedFields) {
  const from: Partial<InheritedFields> = {};
  const to: Partial<InheritedFields> = {};
  for (const f of FIELDS) {
    if (before[f] !== after[f]) {
      from[f] = before[f];
      to[f] = after[f];
    }
  }
  return { from, to, changed: Object.keys(to).length > 0 };
}

/** One save of the inherited files as a history entry. `from` and `to` come from `inheritedDiff`. */
export function inheritedSaveEntry(
  call: Call,
  from: Partial<InheritedFields>,
  to: Partial<InheritedFields>,
): HistoryEntry {
  const names = Object.keys(to);
  const label = names.length === 1 ? `edit ${names[0]}` : "edit inherited context";
  return {
    label,
    undo: () => call("context.inherited.save", from),
    redo: () => call("context.inherited.save", to),
  };
}

/** A rule change. `before` is the body it had (null when it did not exist) and
 * `after` the body it has now (null when it was deleted). */
export function inheritedRuleEntry(
  call: Call,
  name: string,
  before: string | null,
  after: string | null,
): HistoryEntry {
  const put = (body: string | null) =>
    body === null
      ? call("context.inherited.rule.delete", { name })
      : call("context.inherited.rule.save", { name, body });
  const label = after === null ? `delete rule ${name}` : before === null ? `add rule ${name}` : `edit rule ${name}`;
  return { label, undo: () => put(before), redo: () => put(after) };
}
