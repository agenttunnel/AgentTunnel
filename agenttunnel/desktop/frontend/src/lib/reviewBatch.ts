import type { ThreadSummary } from "../App";

/** The most requests one batch takes; the daemon refuses more. */
export const MAX_REVIEW_BATCH = 8;

/** Pull and merge request links typed into the wizard: one per line, or
 * separated by spaces or commas. Duplicates drop out; the order is kept. */
export function parseReviewLinks(text: string): string[] {
  const seen = new Set<string>();
  const out: string[] = [];
  for (const part of text.split(/[\s,]+/)) {
    if (!part || seen.has(part)) continue;
    seen.add(part);
    out.push(part);
  }
  return out;
}

/** "PR #7" or "MR !7" from the request link; the plain branch has no number. */
export function requestLabel(url: string): string {
  const pr = /\/pull\/(\d+)/.exec(url);
  if (pr) return `PR #${pr[1]}`;
  const mr = /\/merge_requests\/(\d+)/.exec(url);
  return mr ? `MR !${mr[1]}` : "Branch";
}

/** The live reviews in this thread's batch, in creation order. Empty for a
 * single review, so the batch strip only shows when there is one to switch to. */
export function batchOf(
  threads: ThreadSummary[],
  thread: { reviewBatch?: string },
): ThreadSummary[] {
  if (!thread.reviewBatch) return [];
  const members = threads.filter((t) => t.reviewBatch === thread.reviewBatch && !t.archived);
  // The daemon lists newest first.
  return members.length < 2 ? [] : members.reverse();
}
