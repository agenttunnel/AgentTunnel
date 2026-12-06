// Markdown file references in agent prose and links, including the absolute
// and drive paths agents print in tool output.
import { expect, test } from "bun:test";
import {
  docPathFromHref,
  isLinkableMarkdownPath,
  isMarkdownFileHref,
  joinDocPath,
  remarkMarkdownPaths,
} from "../src/lib/markdownLinks";

test("project-relative, absolute, and drive hrefs name markdown files", () => {
  expect(isMarkdownFileHref("docs/plan.md")).toBe(true);
  expect(isMarkdownFileHref("/Users/me/repo/docs/plan.md")).toBe(true);
  expect(isMarkdownFileHref("C:\\repo\\docs\\plan.md")).toBe(true);
  expect(isMarkdownFileHref("https://example.com/plan.md")).toBe(false);
  expect(isMarkdownFileHref("#steps")).toBe(false);
  expect(isMarkdownFileHref("//cdn/plan.md")).toBe(false);
});

test("bare prose/inline-code paths accept absolute and drive forms, not domains", () => {
  expect(isLinkableMarkdownPath("docs/plan.md")).toBe(true);
  expect(isLinkableMarkdownPath("./plan.md")).toBe(true);
  expect(isLinkableMarkdownPath("plan.md")).toBe(true);
  expect(isLinkableMarkdownPath("/Users/me/repo/plan.md")).toBe(true);
  expect(isLinkableMarkdownPath("C:\\repo\\plan.md")).toBe(true);
  expect(isLinkableMarkdownPath("github.com/agenttunnel/README.md")).toBe(false);
  expect(isLinkableMarkdownPath("https://example.com/plan.md")).toBe(false);
  expect(isLinkableMarkdownPath("~/plan.md")).toBe(false);
  expect(isLinkableMarkdownPath("cat README.md")).toBe(false);
});

test("docPathFromHref strips fragments, queries, and decoding", () => {
  expect(docPathFromHref("docs/plan%20v2.md#steps?x=1")).toBe("docs/plan v2.md");
});

test("joinDocPath resolves relative links against the document's folder", () => {
  expect(joinDocPath("docs/plan.md", "report.md")).toBe("docs/report.md");
  expect(joinDocPath("docs/plan.md", "../README.md")).toBe("docs/../README.md");
  expect(joinDocPath("docs/plan.md", "/abs/report.md")).toBe("/abs/report.md");
  expect(joinDocPath("docs/plan.md", "C:\\abs\\report.md")).toBe("C:\\abs\\report.md");
  expect(joinDocPath("README.md", "docs/plan.md")).toBe("docs/plan.md");
});

type MdNode = { type: string; value?: string; url?: string; children?: MdNode[] };

test("remarkMarkdownPaths links bare paths, inline code, and absolute paths in prose", () => {
  const tree: MdNode = {
    type: "root",
    children: [
      {
        type: "paragraph",
        children: [
          { type: "text", value: "read docs/plan.md and " },
          { type: "inlineCode", value: "/Users/me/report.md" },
          { type: "text", value: ", not https://example.com/x.md or foo.mdx." },
        ],
      },
    ],
  };
  remarkMarkdownPaths()(tree);
  const links = (tree.children?.[0].children ?? []).filter((n) => n.type === "link");
  expect(links.map((n) => n.url)).toEqual(["docs/plan.md", "/Users/me/report.md"]);
});
