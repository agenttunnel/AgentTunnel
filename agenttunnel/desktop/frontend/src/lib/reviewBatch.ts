import type { ThreadSummary } from "./appTypes";

/** The most requests one batch takes; the daemon refuses more. */
export const MAX_REVIEW_BATCH = 8;

/** The identity of a request link, so spellings of one request count once:
 * http and https, host case, default ports, a trailing slash, /files, a query
 * or a fragment. Mirrors what the daemon compares. */
function requestKey(link: string): string {
  let url: URL;
  try {
    url = new URL(link);
  } catch {
    return link;
  }
  const path = url.pathname.replace(/\/files$/, "").replace(/\/+$/, "");
  return `${url.hostname.toLowerCase()}${path}`;
}

/** Pull and merge request links typed into the wizard: one per line, or
 * separated by spaces or commas. Links to the same request drop out (the first
 * spelling is kept); the order is kept. */
export function parseReviewLinks(text: string): string[] {
  const seen = new Set<string>();
  const out: string[] = [];
  for (const part of text.split(/[\s,]+/)) {
    if (!part) continue;
    const key = requestKey(part);
    if (seen.has(key)) continue;
    seen.add(key);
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
