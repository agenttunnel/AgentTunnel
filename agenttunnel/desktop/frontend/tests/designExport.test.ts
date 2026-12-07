// Design export: file names, and the HTML document around the plan.
// Run with: npm test (bun test tests).
import { expect, test } from "bun:test";

// The markdown renderer imports the desktop runtime, which reads MouseEvent at
// load; the test runtime has no DOM, so a stand-in is set before the import.
(globalThis as { MouseEvent?: unknown }).MouseEvent ??= class {};
const { designFileName, designTitle, exportDesignHtml } = await import("../src/lib/designExport");

test("the file name comes from the plan's first heading", () => {
  expect(designFileName("# Cache the index\n\nBody", "Thread", "md")).toBe("cache-the-index.md");
  expect(designFileName("# Café & Bar: v2!\n", "Thread", "html")).toBe("cafe-bar-v2.html");
});

test("without a heading the thread title names the file, and an empty name falls back", () => {
  expect(designTitle("Just prose", "Auth refactor")).toBe("Auth refactor");
  expect(designFileName("# !!!\n", "", "md")).toBe("design.md");
});

test("the HTML is one document with the plan's prose and no scripts or external links", async () => {
  const html = await exportDesignHtml("# Plan\n\nSome **bold** text.\n\n- one\n- two\n", "Plan");
  expect(html.startsWith("<!doctype html>")).toBe(true);
  expect(html).toContain("<strong>bold</strong>");
  expect(html).toContain("<li>two</li>");
  expect(html).not.toMatch(/<script/i);
  expect(html).not.toMatch(/<link\b/i);
  expect(html).not.toMatch(/https?:\/\//);
});

test("a diagram that cannot be drawn stays as its source, not dropped", async () => {
  // No DOM in the test runtime, so the mermaid render fails: the source is kept.
  const html = await exportDesignHtml("# Plan\n\n```mermaid\nflowchart LR\n  a --> b\n```\n\nAfter.\n", "Plan");
  expect(html).toContain("<pre>flowchart LR\n  a --&gt; b</pre>");
  expect(html).toContain("After.");
  expect(html).not.toContain("```");
});

test("the in-app copy buttons do not leak into the document", async () => {
  const html = await exportDesignHtml("```ts\nconst x = 1;\n```\n", "Plan");
  expect(html).toContain("<code");
  expect(html).not.toContain("md-code-copy");
  expect(html).not.toContain("Copy");
});
