// The findings a review agent reports ride in a ```findings fence.
// Run with: npm test (bun test tests, no extra dependencies).
import { expect, test } from "bun:test";
import { fixTask, findingsClipboardText, parseFindings, requestIndexOf, reviewChatText, reviewSubject, stripFindings } from "../src/lib/reviewFindings";

const fence = (body: string) => "```findings\n" + body + "\n```";

test("findings come out worst first, with bad entries skipped", () => {
  const text = [
    "## Summary\nIt adds a parser.",
    fence(
      JSON.stringify([
        { severity: "nit", file: "a.go", line: 3, title: "Rename x", detail: "x is vague" },
        { severity: "high", file: "b.go", line: 9, title: "Nil deref", detail: "p can be nil" },
        { severity: "weird", file: "c.go", title: "Odd severity" },
        { file: "d.go", line: 1 },
        "not an object",
      ]),
    ),
  ].join("\n\n");
  const got = parseFindings([text]);
  expect(got.map((f) => f.title)).toEqual(["Nil deref", "Odd severity", "Rename x"]);
  expect(got[1]).toMatchObject({ severity: "low", line: 0, file: "c.go" });
});

test("a later pass that repeats a finding replaces it instead of duplicating it", () => {
  const first = fence(JSON.stringify([{ severity: "low", file: "a.go", line: 3, title: "Leak", detail: "old" }]));
  const second = fence(JSON.stringify([{ severity: "high", file: "a.go", line: 3, title: "leak", detail: "new" }]));
  const got = parseFindings([first, second]);
  expect(got).toHaveLength(1);
  expect(got[0]).toMatchObject({ severity: "high", detail: "new" });
});

test("a fence that is not valid JSON, or still open, yields nothing", () => {
  expect(parseFindings([fence("[{oops")])).toEqual([]);
  expect(parseFindings(["```findings\n[{\"title\":\"x\"}]"])).toEqual([]);
  expect(parseFindings([fence('{"title":"not an array"}')])).toEqual([]);
});

test("stripping removes the fence, finished or still streaming, and keeps the prose", () => {
  const done = "Before.\n\n" + fence("[]") + "\n\nAfter.";
  expect(stripFindings(done)).toBe("Before.\n\nAfter.");
  expect(stripFindings("Before.\n\n```findings\n[{\"title\":\"x")).toBe("Before.");
  expect(stripFindings("```ts\nconst a = 1;\n```")).toBe("```ts\nconst a = 1;\n```");
});

test("review chat turns a findings fence into a pointer to the Review view", () => {
  const body = fence(
    JSON.stringify([
      { severity: "high", file: "a.go", line: 3, title: "Leak", detail: "x" },
      { severity: "low", file: "b.go", line: 5, title: "Typo", detail: "y" },
    ]),
  );
  const text = "## Summary\nIt reads the cache.\n\n" + body;
  expect(reviewChatText("solo", text)).toBe("## Summary\nIt reads the cache.\n\nFiled 2 findings — see Review.");
  expect(reviewChatText("solo", "Just prose.")).toBe("Just prose.");
  expect(reviewChatText("user", text)).toBe(text);
  expect(reviewChatText("autopilot", "Autopilot picked a model.")).toBe("Autopilot picked a model.");
  expect(reviewChatText("solo", fence(JSON.stringify([{ file: "a.go", line: 1, title: "One" }])))).toBe(
    "Filed 1 finding — see Review.",
  );
});

test("a fix task names the issue, where it is, and what is being reviewed", () => {
  const task = fixTask(
    [{ key: "k", severity: "high", file: "a.go", line: 12, title: "Nil deref", detail: "p can be nil" }],
    { requests: [{ url: "https://github.com/o/r/pull/7", branch: "agenttunnel/review-7", base: "origin/main" }] },
  );
  for (const want of ["https://github.com/o/r/pull/7", "[high] Nil deref", "a.go:12", "p can be nil", "origin/main"]) {
    expect(task).toContain(want);
  }
  const wholeFile = fixTask(
    [{ key: "k", severity: "nit", file: "", line: 0, title: "T", detail: "" }],
    { requests: [{ url: "", branch: "feature", base: "origin/main" }] },
  );
  expect(wholeFile).toContain("branch feature");
  expect(wholeFile).toContain("the change as a whole");
});

test("a group of findings becomes one numbered brief that names its review", () => {
  const task = fixTask(
    [
      { key: "a", severity: "high", file: "a.go", line: 3, title: "Nil deref", detail: "p can be nil" },
      { key: "b", severity: "low", file: "b.go", line: 0, title: "Missing test", detail: "" },
    ],
    { requests: [{ url: "", branch: "feature", base: "main" }], title: "Review #7: cache" },
  );
  for (const want of ["these 2 issues", '"Review #7: cache"', "1. [high] Nil deref", "a.go:3", "2. [low] Missing test", "Where: b.go\n", "issue by issue"]) {
    expect(task).toContain(want);
  }
  expect(task).not.toContain("\n\n\n");
});

test("a finding names its PR number, and a finding with none counts as the first PR", () => {
  const got = parseFindings([
    fence(
      JSON.stringify([
        { severity: "high", pr: 8, file: "a.go", line: 3, title: "Leak" },
        { severity: "low", pr: "7", file: "a.go", line: 3, title: "Typo" },
        { severity: "low", pr: 0, file: "b.go", line: 1, title: "Name" },
        { severity: "low", pr: true, file: "c.go", line: 1, title: "Bool pr" },
        { severity: "low", pr: -2, file: "d.go", line: 1, title: "Negative pr" },
      ]),
    ),
  ]);
  const byTitle = Object.fromEntries(got.map((f) => [f.title, f.pr]));
  expect(byTitle).toEqual({ Leak: 8, Typo: 7, Name: 0, "Bool pr": 0, "Negative pr": 0 });
});

test("a finding's key carries its PR only when it has one, so older keys stay put", () => {
  const got = parseFindings([
    fence(
      JSON.stringify([
        { file: "a.go", line: 3, title: "Leak" },
        { file: "a.go", line: 3, title: "Leak", pr: 0 },
        { file: "a.go", line: 3, title: "Leak", pr: 7 },
      ]),
    ),
  ]);
  expect(got.map((f) => f.key).sort()).toEqual(["#7 a.go:3:leak", "a.go:3:leak"]);
});

test("the same finding on two PRs is two findings, even for one file and line", () => {
  const got = parseFindings([
    fence(
      JSON.stringify([
        { severity: "high", pr: 7, file: "README.md", line: 2, title: "Stale link" },
        { severity: "high", pr: 8, file: "README.md", line: 2, title: "Stale link" },
      ]),
    ),
  ]);
  expect(got).toHaveLength(2);
  expect(new Set(got.map((f) => f.key)).size).toBe(2);
  expect(got.map((f) => f.pr).sort()).toEqual([7, 8]);
});

const REQUESTS = [
  { url: "https://github.com/o/r/pull/7", branch: "feat-a", base: "main" },
  { url: "https://github.com/o/r/pull/8", branch: "feat-b", base: "develop" },
];

test("a fix across PRs names each finding's PR and lists every PR link", () => {
  const task = fixTask(
    [
      { key: "a", severity: "high", pr: 8, file: "a.go", line: 3, title: "Nil deref", detail: "p can be nil" },
      { key: "b", severity: "low", pr: 0, file: "b.go", line: 0, title: "Missing test", detail: "" },
    ],
    { requests: REQUESTS, title: "Review #7: cache" },
  );
  for (const want of [
    "these 2 issues",
    "2 requests together",
    "- PR #7: https://github.com/o/r/pull/7 (branch feat-a, compared with main)",
    "- PR #8: https://github.com/o/r/pull/8 (branch feat-b, compared with develop)",
    '"Review #7: cache"',
    "1. [high] Nil deref",
    "Where: PR #8, a.go:3",
    "2. [low] Missing test",
    "Where: PR #7, b.go",
  ]) {
    expect(task).toContain(want);
  }
  expect(task).not.toContain("\n\n\n");
});

test("a single-PR fix keeps the one-review wording, with no PR labels", () => {
  const task = fixTask(
    [{ key: "a", severity: "high", pr: 7, file: "a.go", line: 3, title: "Nil deref", detail: "" }],
    { requests: [REQUESTS[0]] },
  );
  expect(task).toContain("found while reviewing https://github.com/o/r/pull/7 (branch feat-a, compared with main).");
  expect(task).toContain("Where: a.go:3");
  expect(task).not.toContain("PR #");
});

test("a branch review with no PR link is named by its branch", () => {
  const task = fixTask(
    [{ key: "a", severity: "nit", file: "", line: 0, title: "T", detail: "" }],
    { requests: [{ url: "", branch: "feature", base: "main" }] },
  );
  expect(task).toContain("branch feature");
  expect(task).toContain("the change as a whole");
});

test("a finding that names a PR the review does not cover falls to the first PR", () => {
  const task = fixTask(
    [{ key: "a", severity: "low", pr: 99, file: "a.go", line: 1, title: "Stray", detail: "" }],
    { requests: REQUESTS },
  );
  expect(task).toContain("Where: PR #7, a.go:1");
});

test("requestIndexOf maps a finding's PR to its request, first PR by default", () => {
  expect(requestIndexOf(REQUESTS, 8)).toBe(1);
  expect(requestIndexOf(REQUESTS, 0)).toBe(0);
  expect(requestIndexOf(REQUESTS, 42)).toBe(0);
});

test("reviewSubject names each link, or the branch when there is none", () => {
  expect(reviewSubject(REQUESTS)).toBe("https://github.com/o/r/pull/7, https://github.com/o/r/pull/8");
  expect(reviewSubject([{ url: "", branch: "feature", base: "main" }])).toBe("branch feature");
});

test("the clipboard copy names the review and each finding's place", () => {
  const findings = [
    { key: "a", severity: "high" as const, pr: 8, file: "a.go", line: 3, title: "Nil deref", detail: "p can be nil\nline two" },
    { key: "b", severity: "nit" as const, pr: 0, file: "", line: 0, title: "Rename", detail: "" },
  ];
  const multi = findingsClipboardText(findings, { requests: REQUESTS, title: "Review #7, #8" });
  expect(multi).toBe(
    [
      "## Review findings — Review #7, #8",
      "Review of https://github.com/o/r/pull/7, https://github.com/o/r/pull/8.",
      "",
      "- **[high]** Nil deref — `a.go:3` — PR #8",
      "  p can be nil",
      "  line two",
      "- **[nit]** Rename — PR #7",
    ].join("\n"),
  );
  const single = findingsClipboardText(findings.slice(0, 1), { requests: [REQUESTS[0]] });
  expect(single).toContain("## Review findings\n");
  expect(single).toContain("- **[high]** Nil deref — `a.go:3`");
  expect(single).not.toContain("PR #");
  expect(findingsClipboardText([], { requests: REQUESTS })).toBe("");
});
