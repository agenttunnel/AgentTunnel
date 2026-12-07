import { createElement } from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { Markdown, renderMermaid } from "../components/Markdown";
import { MERMAID_FENCE } from "./diagrams";

/** The plan's title: its first heading outside a code fence, else the thread's title. */
export function designTitle(plan: string, threadTitle: string): string {
  let fenced = false;
  for (const line of plan.split("\n")) {
    if (/^\s*(```|~~~)/.test(line)) {
      fenced = !fenced;
    } else if (!fenced) {
      const heading = /^#\s+(.+?)\s*$/.exec(line);
      if (heading) return heading[1];
    }
  }
  return threadTitle || "Design";
}

/** A file name from the plan's title, e.g. "Cache the index" -> "cache-the-index.md". */
export function designFileName(plan: string, threadTitle: string, ext: "md" | "html"): string {
  const slug = designTitle(plan, threadTitle)
    .normalize("NFKD")
    .replace(/[̀-ͯ]/g, "")
    .toLowerCase()
    .replace(/[^a-z0-9]+/g, "-")
    .replace(/^-+|-+$/g, "")
    .slice(0, 60)
    .replace(/-+$/, "");
  return `${slug || "design"}.${ext}`;
}

/**
 * The plan as HTML: the app's own markdown renderer for the prose, and each
 * ```mermaid fence drawn to SVG and inlined. The file has no scripts, no remote
 * images, and a small fixed stylesheet on a white page.
 */
export async function exportDesignHtml(plan: string, title: string): Promise<string> {
  const parts: string[] = [];
  let last = 0;
  for (const match of plan.matchAll(MERMAID_FENCE)) {
    parts.push(markdownHtml(plan.slice(last, match.index)));
    parts.push(await diagramHtml(match[1].replace(/\n$/, "")));
    last = match.index + match[0].length;
  }
  parts.push(markdownHtml(plan.slice(last)));

  return [
    "<!doctype html>",
    '<html lang="en">',
    "<head>",
    '<meta charset="utf-8">',
    '<meta name="viewport" content="width=device-width, initial-scale=1">',
    `<title>${escapeHtml(title)}</title>`,
    `<style>${STYLE}</style>`,
    "</head>",
    "<body>",
    `<main>${parts.join("\n")}</main>`,
    "</body>",
    "</html>",
    "",
  ].join("\n");
}

function markdownHtml(text: string): string {
  if (!text.trim()) return "";
  const html = renderToStaticMarkup(createElement(Markdown, { text }));
  // The app's controls are not part of a document: drop the copy buttons (and
  // the code header's other chrome) and turn the in-app file and heading links
  // into plain text. A remote image would make the file load from the network,
  // so each image becomes its alt text.
  return html
    .replace(/<button type="button" class="md-code-copy[\s\S]*?<\/button>/g, "")
    .replace(/<div class="md-code-head">([\s\S]*?)<\/div>/g, (_, inner: string) => {
      const lang = /<span class="md-code-lang">[\s\S]*?<\/span>/.exec(inner)?.[0];
      return lang ? `<div class="md-code-head">${lang}</div>` : "";
    })
    .replace(/<button type="button" class="md-file-link"[^>]*>([\s\S]*?)<\/button>/g, "$1")
    .replace(/<img\b([^>]*)>/g, (_, attrs: string) => {
      const alt = /\balt="([^"]*)"/.exec(attrs)?.[1];
      return `<span class="image-alt">${alt || "image"}</span>`;
    });
}

async function diagramHtml(source: string): Promise<string> {
  try {
    // Pinned to the light theme: the file is a white page whatever theme is open.
    return `<div class="diagram">${await renderMermaid(source, "default")}</div>`;
  } catch {
    return `<pre>${escapeHtml(source)}</pre>`;
  }
}

function escapeHtml(text: string): string {
  return text.replace(/[&<>"']/g, (c) => ESCAPES[c]);
}

const ESCAPES: Record<string, string> = { "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;", "'": "&#39;" };

const STYLE = `
body { margin: 0; background: #fff; color: #1f2328; font: 16px/1.6 system-ui, -apple-system, sans-serif; }
main { max-width: 860px; margin: 0 auto; padding: 32px 24px 64px; }
h1, h2, h3, h4 { line-height: 1.25; }
pre, code { font: 13px/1.5 ui-monospace, Menlo, monospace; }
pre { padding: 12px; overflow: auto; background: #f6f8fa; border-radius: 6px; }
code { padding: 1px 4px; background: #f6f8fa; border-radius: 4px; }
pre code { padding: 0; background: none; }
table { border-collapse: collapse; }
th, td { padding: 6px 10px; border: 1px solid #d0d7de; text-align: left; vertical-align: top; }
blockquote { margin: 0; padding-left: 16px; border-left: 3px solid #d0d7de; color: #57606a; }
.md-code-head { padding: 4px 10px; border-bottom: 1px solid #d0d7de; }
.md-code-lang { font: 11px/1.5 ui-monospace, Menlo, monospace; color: #57606a; }
.image-alt { color: #57606a; font-style: italic; }
.diagram { margin: 16px 0; overflow-x: auto; }
.diagram svg { max-width: 100%; height: auto; }
`;
