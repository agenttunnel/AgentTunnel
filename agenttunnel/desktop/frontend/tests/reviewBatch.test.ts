// Multi-request review batches: link parsing, request labels, and the batch strip's members.
// Run with: npm test (bun test tests, no extra dependencies).
import { expect, test } from "bun:test";
import type { ThreadSummary } from "../src/App";
import { batchOf, parseReviewLinks, requestLabel } from "../src/lib/reviewBatch";

const thread = (over: Partial<ThreadSummary> & { id: string }) =>
  ({ title: over.id, messages: 0, agents: 0, autoMode: false, ...over }) as ThreadSummary;

test("links split on lines, spaces and commas, drop duplicates, and keep their order", () => {
  const text = [
    "https://github.com/o/r/pull/1",
    "https://github.com/o/r/pull/2, https://github.com/o/r/pull/1",
    "  https://gitlab.com/g/p/-/merge_requests/3\n",
  ].join("\n");
  expect(parseReviewLinks(text)).toEqual([
    "https://github.com/o/r/pull/1",
    "https://github.com/o/r/pull/2",
    "https://gitlab.com/g/p/-/merge_requests/3",
  ]);
  expect(parseReviewLinks("  \n , ")).toEqual([]);
});

test("spellings of one request count once, and the first spelling is kept", () => {
  const text = [
    "https://github.com/o/r/pull/1",
    "https://github.com/o/r/pull/1/",
    "https://github.com/o/r/pull/1/files",
    "https://github.com/o/r/pull/1?tab=files",
    "https://github.com/o/r/pull/1#discussion",
    "http://github.com/o/r/pull/1",
    "https://GitHub.com/o/r/pull/1",
    "https://github.com:443/o/r/pull/1",
    "https://github.com/o/r/pull/2",
  ].join("\n");
  expect(parseReviewLinks(text)).toEqual([
    "https://github.com/o/r/pull/1",
    "https://github.com/o/r/pull/2",
  ]);
  // A later spelling with a different path is a different request.
  expect(parseReviewLinks("https://github.com/o/r/pull/1\nhttps://github.com/o/r/pull/10")).toHaveLength(2);
});

test("request labels name the PR or MR number, or fall back to the branch", () => {
  expect(requestLabel("https://github.com/o/r/pull/7")).toBe("PR #7");
  expect(requestLabel("https://gitlab.com/g/p/-/merge_requests/12")).toBe("MR !12");
  expect(requestLabel("")).toBe("Branch");
});

test("a batch lists its live members in creation order, sharing the first review's id", () => {
  // thread.list is newest first.
  const threads = [
    thread({ id: "c", reviewBatch: "a" }),
    thread({ id: "x", reviewBatch: "other" }),
    thread({ id: "b", reviewBatch: "a" }),
    thread({ id: "a", reviewBatch: "a" }),
    thread({ id: "gone", reviewBatch: "a", archived: true }),
  ];
  expect(batchOf(threads, { reviewBatch: "a" }).map((t) => t.id)).toEqual(["a", "b", "c"]);
});

test("a single review, or a batch with one live member, has no strip", () => {
  const threads = [thread({ id: "a", reviewBatch: "a" }), thread({ id: "solo" })];
  expect(batchOf(threads, { reviewBatch: "a" })).toEqual([]);
  expect(batchOf(threads, {})).toEqual([]);
});
