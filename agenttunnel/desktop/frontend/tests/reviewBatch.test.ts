// Review requests: link parsing, request labels and numbers.
// Run with: npm test (bun test tests, no extra dependencies).
import { expect, test } from "bun:test";
import { parseReviewLinks, requestLabel, requestNumber } from "../src/lib/reviewBatch";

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

test("request numbers match the label's number, and a branch has none", () => {
  expect(requestNumber("https://github.com/o/r/pull/7")).toBe(7);
  expect(requestNumber("https://gitlab.com/g/p/-/merge_requests/12")).toBe(12);
  expect(requestNumber("")).toBe(0);
});
