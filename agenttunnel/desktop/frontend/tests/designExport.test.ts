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

test("the title skips '#' lines inside code fences", () => {
  expect(designTitle("Intro\n\n```sh\n# install deps\n```\n", "Thread")).toBe("Thread");
  expect(designTitle("```sh\n# install deps\n```\n\n# Real title\n", "Thread")).toBe("Real title");
});

test("an empty mermaid fence does not swallow the text after it", async () => {
  const html = await exportDesignHtml(
    "# Plan\n\n```mermaid\n```\n\nAfter the fence.\n\n```mermaid\nflowchart LR\n  a --> b\n```\n",
    "Plan",
  );
  expect(html).toContain("After the fence.");
  expect(html).toContain("<pre>flowchart LR\n  a --&gt; b</pre>");
});

test("a remote image becomes its alt text, so the file makes no network requests", async () => {
  const html = await exportDesignHtml("![Login flow](https://example.com/p.png)\n", "Plan");
  expect(html).not.toContain("<img");
  expect(html).not.toMatch(/https?:\/\//);
  expect(html).toContain("Login flow");
});

test("a code block keeps its language label and no button", async () => {
  const html = await exportDesignHtml("```ts\nconst x = 1;\n```\n", "Plan");
  expect(html).toContain('<span class="md-code-lang">ts</span>');
  expect(html).not.toContain("<button");
});

test("the page is dressed: mast, gold-accented dark palette, and a colophon that counts", async () => {
  const html = await exportDesignHtml(
    "# Plan\n\n```mermaid\nflowchart LR\n  a --> b\n```\n\n```mermaid\nflowchart TD\n  c --> d\n```\n",
    "Plan",
  );
  expect(html).toContain('<header class="mast">');
  expect(html).toContain('<footer class="colophon">');
  // The dark base and the gold section accent, so the redesign is observable.
  expect(html).toContain("background: #050714");
  expect(html).toContain("#ffd60a");
  expect(html).toContain("@media print");
  expect(html).toContain("2 diagrams");
  expect(html).toMatch(/diagrams? · exported .* with AgentTunnel/);
});
