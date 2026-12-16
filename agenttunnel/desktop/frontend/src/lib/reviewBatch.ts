import type { LeadRuntimeView } from "./appTypes";
import type { Rpc } from "./rpc";
import { createParams } from "./threads";

/** The most requests one review takes; the daemon refuses more. */
export const MAX_REVIEW_REQUESTS = 8;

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

/** The PR or MR number in a request link; 0 for the plain branch. */
export function requestNumber(url: string): number {
  const m = /\/(?:pull|merge_requests)\/(\d+)/.exec(url);
  return m ? Number(m[1]) : 0;
}

/** The requests of one project that one review thread reads. */
export type ReviewGroup = { projectId: string; projectName: string; urls: string[] };

/** Picked requests as one group per project, in the projects' order and keeping
 * the order they were picked in. A request whose project is gone drops out. */
export function groupByProject(
  picked: Iterable<{ projectId: string; url: string }>,
  projects: { id: string; name: string }[],
): ReviewGroup[] {
  const urls = new Map<string, string[]>();
  for (const { projectId, url } of picked) {
    const list = urls.get(projectId);
    if (list) list.push(url);
    else urls.set(projectId, [url]);
  }
  return projects.flatMap((p) => {
    const list = urls.get(p.id);
    return list ? [{ projectId: p.id, projectName: p.name, urls: list }] : [];
  });
}

type Caller = Pick<Rpc, "call">;

/** What a new review thread runs with. */
export type ReviewSetup = { runtime: LeadRuntimeView; agents?: number };

/** Opens the links on an empty review thread. The daemon takes all or none. */
export async function openRequests(rpc: Caller, threadId: string, urls: string[]): Promise<void> {
  if (urls.length === 1) await rpc.call("review.open", { threadId, url: urls[0] });
  else await rpc.call("review.openMany", { threadId, urls });
}

const startTurn = (rpc: Caller, threadId: string, text: string) =>
  rpc.call("thread.turn.start", { threadId, text, detach: true });

/** Makes a review thread of a project with the links open on it, and starts it
 * when `opener` is given. A failure leaves no half-made thread behind. */
export async function createReviewThread(
  rpc: Caller,
  projectId: string,
  urls: string[],
  { runtime, agents }: ReviewSetup,
  opener?: string,
): Promise<string> {
  const { threadId } = await rpc.call<{ threadId: string }>("thread.create", createParams(projectId));
  try {
    await rpc.call("thread.setSolo", { threadId, ...runtime });
    await rpc.call("thread.setInterview", { threadId, enabled: true, ...(agents ? { agents } : {}) });
    await openRequests(rpc, threadId, urls);
    if (opener) await startTurn(rpc, threadId, opener);
  } catch (e) {
    await rpc.call("thread.delete", { threadId, removeWorktree: true }).catch(() => undefined);
    throw e;
  }
  return threadId;
}

export type FailedReview = {
  projectId: string;
  projectName: string;
  message: string;
  /** The links are open on a thread that did not start, so picking them again
   * would review them twice. */
  opened?: boolean;
};

export type StartedReviews = {
  started: { projectId: string; threadId: string }[];
  failed: FailedReview[];
};

/** Starts one review per group, all at once; one project failing does not stop
 * the others. `reuse` is an empty thread already set up for review, which takes
 * its project's group instead of a new thread and is never deleted. */
export async function startReviews(
  rpc: Caller,
  groups: ReviewGroup[],
  setup: ReviewSetup,
  opener: string,
  reuse?: { projectId: string; threadId: string },
): Promise<StartedReviews> {
  const results = await Promise.all(
    groups.map(async ({ projectId, projectName, urls }): Promise<StartedReviews["started"][number] | FailedReview> => {
      let opened = false;
      try {
        if (reuse?.projectId !== projectId) {
          return { projectId, threadId: await createReviewThread(rpc, projectId, urls, setup, opener) };
        }
        await openRequests(rpc, reuse.threadId, urls);
        opened = true;
        await startTurn(rpc, reuse.threadId, opener);
        return { projectId, threadId: reuse.threadId };
      } catch (e) {
        const reason = e instanceof Error ? e.message : String(e);
        const message = opened ? `Opened on this thread but not started, so press Read the PR there. ${reason}` : reason;
        return { projectId, projectName, message, opened };
      }
    }),
  );
  // Kept in the groups' order, so the caller's first group is the first started.
  return {
    started: results.flatMap((r) => ("threadId" in r ? [r] : [])),
    failed: results.flatMap((r) => ("message" in r ? [r] : [])),
  };
}
