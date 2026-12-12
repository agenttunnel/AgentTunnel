// What a save of the inherited context (the guide, log and improvements files)
// sends. Both the aside panel and the page save through this.

/** The inherited files the save RPC takes, as the page and panel hold them. */
export type InheritedFields = { guide: string; log: string; improvements: string };

const FIELDS = ["guide", "log", "improvements"] as const;

/** The new values of the fields that differ between two snapshots, or null when
 * none do. A save sends only these: it must not rewrite a file the user did not
 * touch, since agents append to the log mid-turn. */
export function inheritedDiff(before: InheritedFields, after: InheritedFields): Partial<InheritedFields> | null {
  const changes: Partial<InheritedFields> = {};
  for (const f of FIELDS) {
    if (before[f] !== after[f]) changes[f] = after[f];
  }
  return Object.keys(changes).length > 0 ? changes : null;
}
