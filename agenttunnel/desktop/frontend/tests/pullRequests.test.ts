import { describe, expect, test } from "bun:test";
import {
  NO_FILTERS,
  UNASSIGNED,
  ago,
  assigneeNames,
  checksSummary,
  commentCounts,
  countLabel,
  dropVanished,
  groupThreads,
  latestPicks,
  filterRows,
  groupRows,
  mergeListings,
  sortRows,
  type PullDetail,
  type PullSummary,
  type RepoListing,
} from "../src/lib/pullRequests";

const row = (number: number, extra: Partial<PullSummary> = {}): PullSummary => ({
  number,
  title: `request ${number}`,
  url: `https://github.com/o/r/pull/${number}`,
  state: "open",
  author: "ann",
  createdAt: "2026-12-01T00:00:00Z",
  updatedAt: "2026-12-01T00:00:00Z",
  head: "feat",
  base: "main",
  ...extra,
});

const ready = (requests: PullSummary[], extra: Partial<RepoListing> = {}): RepoListing => ({
  status: "ready",
  provider: "github",
  repo: "github.com/o/r",
  viewer: "me",
  requests,
  ...extra,
});

const projects = [
  { id: "a", name: "A" },
  { id: "b", name: "B" },
];

describe("mergeListings", () => {
  test("lists a repository shared by two projects once", () => {
    const listed = mergeListings(projects, new Map([["a", ready([row(1)])], ["b", ready([row(1)])]]));
    expect(listed.rows.map((r) => r.projectId)).toEqual(["a"]);
  });

  test("reports unreadable projects, but skips ones with no forge remote unless alone", () => {
    const none: RepoListing = { status: "unsupported", message: "No origin remote", requests: [] };
    const login: RepoListing = { status: "unauthenticated", message: "Run gh auth login.", requests: [] };
    expect(mergeListings(projects, new Map([["a", none], ["b", login]])).problems.map((p) => p.projectId)).toEqual(["b"]);
    expect(mergeListings([projects[0]], new Map([["a", none]])).problems).toHaveLength(1);
  });

  test("says when a repository holds more than it listed", () => {
    const listed = mergeListings(projects, new Map([["a", ready([row(1)], { total: 3000 })]]));
    expect(listed.clipped).toEqual([{ repo: "github.com/o/r", listed: 1, total: 3000 }]);
  });
});

test("groupRows splits authored, review requested and the rest", () => {
  const listed = mergeListings(
    projects,
    new Map([["a", ready([row(1, { author: "me" }), row(2, { reviewRequested: true }), row(3)])]]),
  );
  expect(groupRows(listed.rows).map((g) => [g.label, g.rows.map((r) => r.number)])).toEqual([
    ["Authored", [1]],
    ["Review requested", [2]],
    ["Others", [3]],
  ]);
});

test("filterRows matches every word, and hides drafts and other check states on request", () => {
  const rows = mergeListings(
    projects,
    new Map([["a", ready([row(12, { labels: [{ name: "bug" }], checks: "failing" }), row(13, { draft: true })])]]),
  ).rows;
  const numbers = (f: Partial<typeof NO_FILTERS>) => filterRows(rows, { ...NO_FILTERS, ...f }).map((r) => r.number);
  expect(numbers({ query: "#12 bug" })).toEqual([12]);
  expect(numbers({ query: "bug 13" })).toEqual([]);
  expect(numbers({ drafts: false })).toEqual([12]);
  expect(numbers({ checks: "failing" })).toEqual([12]);
});

test("sortRows orders by size without reordering its input", () => {
  const rows = mergeListings(projects, new Map([["a", ready([row(1, { additions: 9 }), row(2, { deletions: 1 })])]])).rows;
  expect(sortRows(rows, "size").map((r) => r.number)).toEqual([2, 1]);
  expect(rows.map((r) => r.number)).toEqual([1, 2]);
});

test("ago and checksSummary", () => {
  const now = Date.parse("2026-12-12T12:00:00Z");
  expect(ago("2026-12-12T11:51:00Z", now)).toBe("9m ago");
  expect(ago("2026-11-15T12:00:00Z", now)).toBe("27d ago");
  expect(ago("", now)).toBe("");
  expect(
    checksSummary([
      { name: "a", state: "passing" },
      { name: "b", state: "pending" },
      { name: "c", state: "none" },
    ]),
  ).toEqual({ text: "1 of 2 passing", state: "pending" });
});

test("the assignee filter matches one name or nobody, and search matches names", () => {
  const rows = mergeListings(
    projects,
    new Map([["a", ready([row(1, { assignees: ["zed", "bo"] }), row(2), row(3, { assignees: [] })])]]),
  ).rows;
  const numbers = (f: Partial<typeof NO_FILTERS>) => filterRows(rows, { ...NO_FILTERS, ...f }).map((r) => r.number);
  expect(numbers({ assignee: "bo" })).toEqual([1]);
  expect(numbers({ assignee: UNASSIGNED })).toEqual([2, 3]);
  expect(numbers({ query: "zed" })).toEqual([1]);
  expect(assigneeNames(rows)).toEqual(["bo", "zed"]);
  expect(assigneeNames(rows, "gone")).toEqual(["bo", "gone", "zed"]);
  expect(assigneeNames(rows, UNASSIGNED)).toEqual(["bo", "zed"]);
});

test("inline threads group by file and count as comments", () => {
  const said = { author: "ann", at: "2026-12-01T00:00:00Z" };
  const threads = [
    { path: "b.go", line: 1, comments: [said, said] },
    { path: "a.go", comments: [said] },
    { path: "b.go", line: 9, resolved: true, comments: [said] },
  ];
  expect(groupThreads(threads).map((f) => [f.path, f.threads.map((t) => t.line)])).toEqual([
    ["b.go", [1, 9]],
    ["a.go", [undefined]],
  ]);
  const events = [
    { kind: "commit", ...said },
    { kind: "review", ...said },
  ];
  expect(commentCounts({ events, threads } as unknown as PullDetail)).toEqual({ general: 1, inline: 4 });
  expect(commentCounts({} as PullDetail)).toEqual({ general: 0, inline: 0 });
});

describe("a selection across refreshes", () => {
  const picked = (listings: [string, RepoListing][]) => {
    const { rows } = mergeListings(projects, new Map(listings));
    return new Map(rows.map((r) => [r.url, r]));
  };
  const chosen = picked([["a", ready([row(1), row(2)])]]);
  const after = (listings: [string, RepoListing][], inView = projects) => {
    const map = new Map(listings);
    return [...dropVanished(chosen, map, mergeListings(inView, map).rows).keys()];
  };
  const both = [row(1).url, row(2).url];

  test("drops a request its project no longer lists", () => {
    expect(after([["a", ready([row(1)])]])).toEqual([row(1).url]);
    expect(after([["a", ready([], { total: 0 })]])).toEqual([]);
  });

  test("keeps everything on a failed, clipped or absent listing", () => {
    expect(after([["a", { status: "error", requests: [] }]])).toEqual(both);
    expect(after([["a", ready([row(1)], { total: 40 })]])).toEqual(both);
    // GitLab says no total, so a full page may have left some out.
    expect(after([["a", ready(Array.from({ length: 100 }, (_, i) => row(100 + i)), { provider: "gitlab" })]])).toEqual(both);
    // Scoped to another project.
    expect(after([["b", ready([row(9)], { repo: "github.com/o/other" })]])).toEqual(both);
  });

  test("returns the same map when nothing left", () => {
    expect(dropVanished(chosen, new Map(), [])).toBe(chosen);
  });

  test("a pick follows its request to the project that now lists it", () => {
    const early = picked([["b", ready([row(1)])]]);
    expect(early.get(row(1).url)?.projectId).toBe("b");
    const rows = mergeListings(projects, new Map([["a", ready([row(1)])], ["b", ready([row(1)])]])).rows;
    expect(latestPicks(early.values(), rows).map((r) => r.projectId)).toEqual(["a"]);
    expect(latestPicks(early.values(), []).map((r) => r.projectId)).toEqual(["b"]);
  });
});

test("a partial comment count is never shown as the whole", () => {
  expect(countLabel(0, false)).toBe("0");
  expect(countLabel(200, false)).toBe("200");
  expect(countLabel(200, true)).toBe("200+");
  expect(countLabel(0, true)).toBe("");
});
