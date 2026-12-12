// The files one turn changed, read from the live log's edit tool calls. Pure so
// the rewind cutoff can be tested without rendering the transcript.

import { LIVE_LIMIT, type LiveLine } from "./liveLog";
import { parseToolDiff } from "./toolCalls";

export type FileChange = { path: string; add: number; del: number };

/** Files the turn's edit tool calls touched, with their +/- counts. Null when the
 * log no longer reaches back to the turn's start, so a trimmed log never shows a
 * partial list as the whole turn.
 *
 * `rewoundAt` is the prompt a rewind removed (the log keeps those edits). It
 * caps only a turn that started before it: the turn left on screen. A turn
 * started after the rewind has no cap, so its own edits all count. */
export function turnChanges(lines: LiveLine[], since: string, rewoundAt?: string): FileChange[] | null {
  const start = Date.parse(since);
  if (Number.isNaN(start)) return null;
  const first = lines[0];
  const firstAt = first?.at ? Date.parse(first.at) : first?.startedAt;
  if (lines.length >= LIVE_LIMIT && firstAt !== undefined && firstAt > start) return null;
  const cut = rewoundAt === undefined ? NaN : Date.parse(rewoundAt);
  const end = !Number.isNaN(cut) && start < cut ? cut : undefined;
  const byPath = new Map<string, FileChange>();
  for (const l of lines) {
    const t = l.tool;
    if (!t?.diff || t.status === "failed") continue;
    const at = l.at ? Date.parse(l.at) : l.startedAt;
    if (at === undefined || at < start) continue;
    if (end !== undefined && at >= end) continue;
    const path = t.path || t.name || "file";
    const entry = byPath.get(path) ?? { path, add: 0, del: 0 };
    for (const d of parseToolDiff(t.diff)) {
      if (d.kind === "add") entry.add++;
      else if (d.kind === "delete") entry.del++;
    }
    byPath.set(path, entry);
  }
  return [...byPath.values()];
}
