// Pure tests for the markdown reader's document model and path helpers.
// Run with: bun test tests
import { expect, test } from "bun:test";
import {
  EMPTY_DOC_STATE,
  closeDocument,
  collapseToSinglePane,
  docBasename,
  hasDocument,
  isMarkdownPath,
  isMarkdownWriteCall,
  normalizeDocPath,
  openDocument,
  renameDocument,
  setPaneDocument,
  splitMarkdownPaths,
  splitSecondPane,
} from "../src/lib/markdownDocs";

test("opening documents fills one pane and turns a second document into a split", () => {
  let state = openDocument(EMPTY_DOC_STATE, "docs/plan.md");
  expect(state.open).toEqual(["docs/plan.md"]);
  expect(state.panes).toEqual(["docs/plan.md", null]);
  expect(state.split).toBe(false);

  state = openDocument(state, "docs/report.md", 1);
  expect(state.open).toEqual(["docs/plan.md", "docs/report.md"]);
  expect(state.panes).toEqual(["docs/plan.md", "docs/report.md"]);
  expect(state.split).toBe(true);
});

test("opening an existing document retargets a pane without duplicating the tab", () => {
  let state = openDocument(EMPTY_DOC_STATE, "a.md");
  state = openDocument(state, "b.md", 1);
  state = openDocument(state, "a.md", 1);
  expect(state.open).toEqual(["a.md", "b.md"]);
  expect(state.panes).toEqual(["b.md", "a.md"]);
  expect(state.split).toBe(true);
});

test("a lone document asked for the second pane stays the main one", () => {
  const state = openDocument(EMPTY_DOC_STATE, "a.md", 1);
  expect(state.panes).toEqual(["a.md", null]);
  expect(state.split).toBe(false);
});

test("closing the main document takes its neighbour tab", () => {
  let state = openDocument(EMPTY_DOC_STATE, "a.md");
  state = splitSecondPane(openDocument(state, "b.md"), "b.md");
  const closed = closeDocument(state, "b.md");
  expect(closed.open).toEqual(["a.md"]);
  expect(closed.panes).toEqual(["a.md", null]);
  expect(closed.split).toBe(false);
});

test("closing the last document empties both panes and the tab list", () => {
  const state = closeDocument(openDocument(EMPTY_DOC_STATE, "a.md"), "a.md");
  expect(state).toEqual(EMPTY_DOC_STATE);
});

test("closing the second pane's document collapses the split to a neighbour", () => {
  let state = openDocument(EMPTY_DOC_STATE, "a.md");
  state = openDocument(state, "b.md");
  state = splitSecondPane(state, "b.md");
  const closed = closeDocument(state, "b.md");
  expect(closed.open).toEqual(["a.md"]);
  expect(closed.split).toBe(false);
});

test("renaming a document dedupes two spellings and follows it into a pane", () => {
  let state = openDocument(EMPTY_DOC_STATE, "./docs/plan.md");
  state = openDocument(state, "report.md", 1);
  state = renameDocument(state, "./docs/plan.md", "docs/plan.md");
  expect(state.open).toEqual(["docs/plan.md", "report.md"]);
  expect(state.panes).toEqual(["docs/plan.md", "report.md"]);
  expect(hasDocument(state, "./docs/plan.md")).toBe(false);
});

test("renaming the second pane's document onto the first keeps a distinct pane or collapses", () => {
  let state = openDocument(EMPTY_DOC_STATE, "a.md");
  state = openDocument(state, "b.md", 1);
  state = renameDocument(state, "b.md", "a.md");
  expect(state.open).toEqual(["a.md"]);
  expect(state.panes).toEqual(["a.md", null]);
  expect(state.split).toBe(false);
});

test("split picks a different open document; collapse keeps the tab", () => {
  let state = openDocument(EMPTY_DOC_STATE, "a.md");
  expect(splitSecondPane(state).split).toBe(false);
  state = openDocument(state, "b.md");
  state = splitSecondPane(state);
  expect(state.split).toBe(true);
  expect(state.panes[1]).toBe("a.md");
  const single = collapseToSinglePane(state);
  expect(single.split).toBe(false);
  expect(single.open).toEqual(["a.md", "b.md"]);
});

test("setPaneDocument adds a new document straight into the second pane", () => {
  const state = setPaneDocument(openDocument(EMPTY_DOC_STATE, "a.md"), 1, "b.md");
  expect(state.open).toEqual(["a.md", "b.md"]);
  expect(state.panes).toEqual(["a.md", "b.md"]);
  expect(state.split).toBe(true);
});

test("docBasename handles both slash styles", () => {
  expect(docBasename("docs/plan.md")).toBe("plan.md");
  expect(docBasename("C:\\docs\\plan.md")).toBe("plan.md");
  expect(docBasename("README.md")).toBe("README.md");
});

test("normalizeDocPath cleans dot segments and keeps absolute and drive paths", () => {
  expect(normalizeDocPath("./docs//plan.md")).toBe("docs/plan.md");
  expect(normalizeDocPath("docs/../README.md")).toBe("README.md");
  expect(normalizeDocPath("a/../b/../c.md")).toBe("c.md");
  expect(normalizeDocPath("../outside.md")).toBe("../outside.md");
  expect(normalizeDocPath("/Users/me/../me/docs/plan.md")).toBe("/Users/me/docs/plan.md");
  expect(normalizeDocPath("C:\\work\\docs\\plan.md")).toBe("C:/work/docs/plan.md");
  expect(normalizeDocPath("docs\\plan.md")).toBe("docs/plan.md");
});

test("isMarkdownPath matches .md and .markdown only", () => {
  expect(isMarkdownPath("README.md")).toBe(true);
  expect(isMarkdownPath("docs/Notes.MARKDOWN")).toBe(true);
  expect(isMarkdownPath("docs/plan.md#steps")).toBe(true);
  expect(isMarkdownPath("docs/plan.mdx")).toBe(false);
  expect(isMarkdownPath("docs/plan.txt")).toBe(false);
});

test("only write-shaped tools with markdown paths produce a document", () => {
  expect(isMarkdownWriteCall("Write", "docs/plan.md")).toBe(true);
  expect(isMarkdownWriteCall("Edit", "docs/plan.md")).toBe(true);
  expect(isMarkdownWriteCall("MultiEdit", "docs/plan.md")).toBe(true);
  expect(isMarkdownWriteCall("apply_patch", "docs/plan.md")).toBe(true);
  expect(isMarkdownWriteCall("str_replace_editor", "notes.md")).toBe(true);
  expect(isMarkdownWriteCall("Read", "docs/plan.md")).toBe(false);
  expect(isMarkdownWriteCall("Grep", "docs/plan.md")).toBe(false);
  expect(isMarkdownWriteCall("Delete", "docs/plan.md")).toBe(false);
  expect(isMarkdownWriteCall("Write", "docs/plan.mdx")).toBe(false);
  expect(isMarkdownWriteCall(undefined, "docs/plan.md")).toBe(false);
});

test("splitMarkdownPaths finds bare, absolute, and drive paths in plain text", () => {
  const parts = splitMarkdownPaths(
    "read docs/plan.md, /Users/me/report.md and C:\\work\\notes.markdown plus README.md.",
  );
  expect(parts.filter((p) => p.path).map((p) => p.path)).toEqual([
    "docs/plan.md",
    "/Users/me/report.md",
    "C:/work/notes.markdown",
    "README.md",
  ]);
  expect(parts.map((p) => p.text).join("")).toBe(
    "read docs/plan.md, /Users/me/report.md and C:\\work\\notes.markdown plus README.md.",
  );
});

test("splitMarkdownPaths leaves URLs, domains, and non-markdown files alone", () => {
  const text =
    "see https://example.com/docs/plan.md, github.com/agenttunnel/README.md and foo.mdx (also plan.md:12)";
  const paths = splitMarkdownPaths(text).filter((p) => p.path).map((p) => p.path);
  expect(paths).toEqual(["plan.md"]);
});

test("splitMarkdownPaths stops at a sentence period or closing parenthesis", () => {
  const parts = splitMarkdownPaths("(docs/a.md) and docs/b.md.");
  expect(parts.filter((p) => p.path).map((p) => p.path)).toEqual(["docs/a.md", "docs/b.md"]);
  expect(parts.map((p) => p.text).join("")).toBe("(docs/a.md) and docs/b.md.");
});
