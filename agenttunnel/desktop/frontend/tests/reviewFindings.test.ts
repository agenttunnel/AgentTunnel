// The findings a review agent reports ride in a ```findings fence.
// Run with: npm test (bun test tests, no extra dependencies).
import { expect, test } from "bun:test";
import { fixTask, parseFindings, stripFindings } from "../src/lib/reviewFindings";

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

test("a fix task names the issue, where it is, and what is being reviewed", () => {
  const task = fixTask(
    [{ key: "k", severity: "high", file: "a.go", line: 12, title: "Nil deref", detail: "p can be nil" }],
    { url: "https://github.com/o/r/pull/7", branch: "agenttunnel/review-7", base: "origin/main" },
  );
  for (const want of ["https://github.com/o/r/pull/7", "[high] Nil deref", "a.go:12", "p can be nil", "origin/main"]) {
    expect(task).toContain(want);
  }
  const wholeFile = fixTask(
    [{ key: "k", severity: "nit", file: "", line: 0, title: "T", detail: "" }],
    { url: "", branch: "feature", base: "origin/main" },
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
    { url: "", branch: "feature", base: "main", title: "Review #7: cache" },
  );
  for (const want of ["these 2 issues", '"Review #7: cache"', "1. [high] Nil deref", "a.go:3", "2. [low] Missing test", "Where: b.go\n", "issue by issue"]) {
    expect(task).toContain(want);
  }
  expect(task).not.toContain("\n\n\n");
});
