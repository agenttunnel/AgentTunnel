// The Pull requests page's data: the daemon's reply shapes and how one or many
// projects' listings become the grouped, sorted rows on screen. No React.

export type RequestState = "open" | "merged" | "closed";

export type PullSummary = {
  number: number;
  title: string;
  url: string;
  state: RequestState;
  draft?: boolean;
  author: string;
  createdAt: string;
  updatedAt: string;
  /** Absent on GitLab, whose listing carries no size. */
  additions?: number;
  deletions?: number;
  head: string;
  base: string;
  labels?: { name: string; color?: string }[];
  assignees?: string[];
  review?: "approved" | "changes_requested" | "review_required";
  checks?: "passing" | "failing" | "pending";
  reviewRequested?: boolean;
};

/** The pr.browse reply: one project's repository. */
export type RepoListing = {
  status: "ready" | "none" | "unavailable" | "unauthenticated" | "unsupported" | "error";
  message?: string;
  provider?: "github" | "gitlab";
  repo?: string;
  viewer?: string;
  total?: number;
  requests: PullSummary[];
};

export type Check = { name: string; state: "passing" | "failing" | "pending" | "none"; url?: string };

export type PullEvent = {
  kind: "commit" | "comment" | "review";
  author: string;
  body?: string;
  url?: string;
  state?: string;
  sha?: string;
  at: string;
};

export type PullComment = { author: string; body?: string; url?: string; at: string };

/** An inline discussion on a line of the diff, as pr.view carries it. */
export type PullThread = {
  path: string;
  line?: number;
  resolved?: boolean;
  outdated?: boolean;
  url?: string;
  comments: PullComment[];
};

/** The pr.view reply. */
export type PullDetail = PullSummary & {
  body?: string;
  mergedAt?: string;
  closedAt?: string;
  mergedBy?: string;
  headSha: string;
  changedFiles?: number;
  commits: number;
  reviewers?: { name: string; state: "requested" | "approved" | "changes_requested" | "commented" }[];
  checkRuns?: Check[];
  events?: PullEvent[];
  /** Inline review comments, oldest thread first. `events` holds the rest. */
  threads?: PullThread[];
  conflicting?: boolean;
  /** `threads` holds only part of the inline comments. */
  threadsClipped?: boolean;
  /** Why the inline comments could not be read, in full or in part. */
  threadsError?: string;
};

export type PullRow = PullSummary & {
  /** The project whose origin listed it; detail, diff and review run there. */
  projectId: string;
  projectName: string;
  repo: string;
  provider: "github" | "gitlab";
  mine: boolean;
};

/** A project whose repository could not be listed, and why. */
export type ListingProblem = { projectId: string; projectName: string; message: string };

export type Listed = {
  rows: PullRow[];
  problems: ListingProblem[];
  /** Repositories holding more requests than were listed. */
  clipped: { repo: string; listed: number; total: number }[];
};

/**
 * Joins the listings of the projects in view. Two projects cloned from one
 * repository list it once, under the first. A project with no forge remote is
 * left out quietly unless it is the only one asked for.
 */
export function mergeListings(
  projects: { id: string; name: string }[],
  listings: ReadonlyMap<string, RepoListing>,
): Listed {
  const out: Listed = { rows: [], problems: [], clipped: [] };
  const seen = new Set<string>();
  for (const project of projects) {
    const listing = listings.get(project.id);
    if (!listing) continue;
    if (listing.status !== "ready") {
      if (listing.status !== "unsupported" || projects.length === 1) {
        out.problems.push({ projectId: project.id, projectName: project.name, message: listing.message ?? listing.status });
      }
      continue;
    }
    const repo = listing.repo ?? project.name;
    if (seen.has(repo)) continue;
    seen.add(repo);
    for (const r of listing.requests) {
      out.rows.push({
        ...r,
        projectId: project.id,
        projectName: project.name,
        repo,
        provider: listing.provider ?? "github",
        mine: !!listing.viewer && r.author === listing.viewer,
      });
    }
    if (listing.total && listing.total > listing.requests.length) {
      out.clipped.push({ repo, listed: listing.requests.length, total: listing.total });
    }
  }
  return out;
}

/** How many requests of a state the daemon reads at most. */
const LISTING_PAGE = 100;

/** A listing holding every request of its state, so a link it lacks is gone.
 * GitLab says no total, so there a full page may have left some out. */
function complete({ status, total, requests }: RepoListing): boolean {
  return status === "ready" && (total ? requests.length >= total : requests.length < LISTING_PAGE);
}

/** The picks without those that left the forge's listing (merged or closed):
 * the pick's project listed everything and it was not there, and no other row
 * in view has it. A failed or clipped listing drops nothing. Returns `chosen`
 * itself when all stay. */
export function dropVanished(
  chosen: ReadonlyMap<string, PullRow>,
  listings: ReadonlyMap<string, RepoListing>,
  rows: PullRow[],
): ReadonlyMap<string, PullRow> {
  const inView = new Set(rows.map((r) => r.url));
  const kept = [...chosen].filter(([url, pick]) => {
    const listing = listings.get(pick.projectId);
    return inView.has(url) || !listing || !complete(listing) || listing.requests.some((r) => r.url === url);
  });
  return kept.length === chosen.size ? chosen : new Map(kept);
}

/** Each pick as the rows now have it. Two clones of one repository can hand a
 * request from one project to the other as their listings load. */
export function latestPicks(chosen: Iterable<PullRow>, rows: PullRow[]): PullRow[] {
  const latest = new Map(rows.map((r) => [r.url, r]));
  return [...chosen].map((pick) => latest.get(pick.url) ?? pick);
}

export type SortKey = "updated" | "created" | "size" | "title";

export const SORT_LABEL: Record<SortKey, string> = {
  updated: "Recently updated",
  created: "Newest",
  size: "Smallest",
  title: "Title",
};

export function sortRows(rows: PullRow[], key: SortKey): PullRow[] {
  const size = (r: PullRow) => (r.additions ?? 0) + (r.deletions ?? 0);
  return [...rows].sort((a, b) => {
    switch (key) {
      case "created":
        return Date.parse(b.createdAt) - Date.parse(a.createdAt);
      case "size":
        return size(a) - size(b);
      case "title":
        return a.title.localeCompare(b.title);
      default:
        return Date.parse(b.updatedAt) - Date.parse(a.updatedAt);
    }
  });
}

/** The assignee filter's "nobody". No forge allows it as a user name. */
export const UNASSIGNED = "*";

export type Filters = {
  query: string;
  drafts: boolean;
  checks: "" | "passing" | "failing" | "pending";
  /** A user name, UNASSIGNED, or "" for anyone. */
  assignee: string;
};

export const NO_FILTERS: Filters = { query: "", drafts: true, checks: "", assignee: "" };

/** The names the assignee filter offers: everyone assigned in `rows`, and the
 * one already picked, so the control never shows a choice it does not list. */
export function assigneeNames(rows: PullRow[], picked = ""): string[] {
  const names = new Set(rows.flatMap((r) => r.assignees ?? []));
  if (picked && picked !== UNASSIGNED) names.add(picked);
  return [...names].sort((a, b) => a.localeCompare(b));
}

/** Every word of the query must appear somewhere in the row. */
export function filterRows(rows: PullRow[], { query, drafts, checks, assignee }: Filters): PullRow[] {
  const words = query.toLowerCase().split(/\s+/).filter(Boolean);
  return rows.filter((r) => {
    if (!drafts && r.draft) return false;
    if (checks && r.checks !== checks) return false;
    if (assignee === UNASSIGNED && r.assignees?.length) return false;
    if (assignee && assignee !== UNASSIGNED && !r.assignees?.includes(assignee)) return false;
    if (words.length === 0) return true;
    const names = [...(r.assignees ?? []), ...(r.labels ?? []).map((l) => l.name)];
    const text = [`#${r.number}`, r.title, r.author, r.head, r.repo, r.projectName, ...names]
      .join("\n")
      .toLowerCase();
    return words.every((w) => text.includes(w));
  });
}

export type Group = { key: "mine" | "asked" | "others"; label: string; rows: PullRow[] };

/** The viewer's own requests, then those waiting on their review, then the rest. */
export function groupRows(rows: PullRow[]): Group[] {
  const groups: Group[] = [
    { key: "mine", label: "Authored", rows: [] },
    { key: "asked", label: "Review requested", rows: [] },
    { key: "others", label: "Others", rows: [] },
  ];
  for (const r of rows) groups[r.mine ? 0 : r.reviewRequested ? 1 : 2].rows.push(r);
  return groups.filter((g) => g.rows.length > 0);
}

/** Inline threads by file, files in the order their first thread appeared. */
export function groupThreads(threads: PullThread[]): { path: string; threads: PullThread[] }[] {
  const files = new Map<string, PullThread[]>();
  for (const t of threads) {
    const list = files.get(t.path);
    if (list) list.push(t);
    else files.set(t.path, [t]);
  }
  return [...files].map(([path, list]) => ({ path, threads: list }));
}

/** How many comments a request has: general ones with review verdicts, and inline ones. */
export function commentCounts(detail: PullDetail): { general: number; inline: number } {
  return {
    general: (detail.events ?? []).filter((e) => e.kind !== "commit").length,
    inline: (detail.threads ?? []).reduce((n, t) => n + t.comments.length, 0),
  };
}

/** A comment count that does not pass a part off as the whole: "12", "200+",
 * or nothing when none of an incomplete set was read. */
export function countLabel(count: number, partial: boolean): string {
  if (!partial) return String(count);
  return count > 0 ? `${count}+` : "";
}

/** "9m ago", "3h ago", "27d ago". */
export function ago(iso: string, now = Date.now()): string {
  const at = Date.parse(iso);
  if (!Number.isFinite(at) || at <= 0) return "";
  const minutes = Math.max(0, Math.floor((now - at) / 60_000));
  if (minutes < 1) return "now";
  if (minutes < 60) return `${minutes}m ago`;
  const hours = Math.floor(minutes / 60);
  if (hours < 24) return `${hours}h ago`;
  const days = Math.floor(hours / 24);
  return days < 365 ? `${days}d ago` : `${Math.floor(days / 365)}y ago`;
}

/** The one-line verdict over a request's checks, and the bucket to color it. */
export function checksSummary(runs: Check[]): { text: string; state: Check["state"] } {
  const counted = runs.filter((c) => c.state !== "none");
  if (counted.length === 0) return { text: "No checks", state: "none" };
  const passing = counted.filter((c) => c.state === "passing").length;
  const state = counted.some((c) => c.state === "failing")
    ? "failing"
    : counted.some((c) => c.state === "pending")
      ? "pending"
      : "passing";
  return { text: `${passing} of ${counted.length} passing`, state };
}

/** The command that checks a request out in a terminal. */
export function checkoutCommand(provider: "github" | "gitlab", number: number): string {
  return provider === "gitlab" ? `glab mr checkout ${number}` : `gh pr checkout ${number}`;
}
