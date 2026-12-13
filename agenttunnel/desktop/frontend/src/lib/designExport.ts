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
 * The design as HTML: the app's own markdown renderer for the prose, and each
 * ```mermaid fence drawn to SVG and inlined. The file has no scripts, no remote
 * fonts or images, and one fixed dark stylesheet — a deep navy page with gold
 * and violet washes, diagrams on white panels, in the register of a modern
 * product site — and a print palette of the same document on white.
 */
export async function exportDesignHtml(plan: string, title: string): Promise<string> {
  const parts: string[] = [];
  let last = 0;
  let diagrams = 0;
  for (const match of plan.matchAll(MERMAID_FENCE)) {
    parts.push(markdownHtml(plan.slice(last, match.index)));
    parts.push(await diagramHtml(match[1].replace(/\n$/, "")));
    diagrams++;
    last = match.index + match[0].length;
  }
  parts.push(markdownHtml(plan.slice(last)));

  return [
    "<!doctype html>",
    '<html lang="en">',
    "<head>",
    '<meta charset="utf-8">',
    '<meta name="viewport" content="width=device-width, initial-scale=1">',
    '<meta name="color-scheme" content="dark light">',
    `<title>${escapeHtml(title)}</title>`,
    `<style>${STYLE}</style>`,
    "</head>",
    "<body>",
    '<header class="mast"><span class="mark">AgentTunnel</span><span class="kind">Design document</span></header>',
    `<main>${parts.join("\n")}</main>`,
    '<footer class="colophon">',
    `<span>${escapeHtml(title)}</span>`,
    `<span>${diagrams} ${diagrams === 1 ? "diagram" : "diagrams"} · exported ${exportDate()} with AgentTunnel</span>`,
    "</footer>",
    "</body>",
    "</html>",
    "",
  ].join("\n");
}

function exportDate(): string {
  return new Date().toLocaleDateString("en-US", { year: "numeric", month: "long", day: "numeric" });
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
:root { color-scheme: dark; }
body {
  margin: 0;
  background: #050714;
  color: #e8ebff;
  font: 16px/1.7 ui-sans-serif, system-ui, -apple-system, "Segoe UI", Roboto, sans-serif;
  -webkit-font-smoothing: antialiased;
}
/* Aurora washes: violet down from the top right, gold along the left. */
body::before {
  content: "";
  position: fixed;
  inset: 0;
  z-index: -1;
  background:
    radial-gradient(52rem 32rem at 88% -6rem, rgba(124, 92, 255, 0.30), transparent 65%),
    radial-gradient(38rem 26rem at -6rem 8rem, rgba(255, 214, 10, 0.12), transparent 60%),
    radial-gradient(60rem 40rem at 45% 130%, rgba(64, 98, 255, 0.16), transparent 70%);
}
main { max-width: 50rem; margin: 0 auto; padding: 2.5rem 1.5rem 3rem; }
.mast {
  max-width: 50rem;
  margin: 0 auto;
  padding: 1.2rem 1.5rem 0;
  display: flex;
  align-items: center;
  justify-content: space-between;
  font-size: 0.72rem;
  letter-spacing: 0.16em;
  text-transform: uppercase;
}
.mast .mark { color: #ffd60a; font-weight: 700; }
.mast .kind { color: #8b93c4; }
h1, h2, h3, h4 { line-height: 1.15; letter-spacing: -0.015em; color: #ffffff; }
h1 {
  margin: 2.4rem 0 1rem;
  font-size: clamp(2.1rem, 5.5vw, 3.1rem);
  font-weight: 800;
  background: linear-gradient(105deg, #ffffff 40%, #b7c1ff 75%, #8f7bff);
  -webkit-background-clip: text;
  background-clip: text;
  color: transparent;
}
h2 {
  display: flex;
  align-items: center;
  gap: 0.6rem;
  margin-top: 3.2rem;
  font-size: 1.55rem;
  font-weight: 700;
}
h2::before {
  content: "";
  width: 1.5rem;
  height: 0.22rem;
  flex: none;
  border-radius: 2px;
  background: linear-gradient(90deg, #ffd60a, #7c5cff);
}
h3 { margin-top: 2.1rem; font-size: 1.2rem; font-weight: 700; }
h4 { font-size: 1.02rem; font-weight: 700; }
p { margin: 1rem 0; }
a { color: #ffd60a; }
ul, ol { padding-left: 1.4rem; }
li { margin: 0.35rem 0; }
strong { color: #ffffff; }
hr { border: none; border-top: 1px solid rgba(139, 147, 196, 0.25); margin: 3rem 0; }
pre, code { font: 0.82rem/1.6 ui-monospace, "SF Mono", Menlo, Consolas, monospace; }
pre {
  padding: 1rem 1.1rem;
  overflow: auto;
  background: #0b1030;
  border: 1px solid rgba(139, 147, 196, 0.22);
  border-radius: 0.75rem;
}
code { padding: 0.1em 0.4em; background: rgba(124, 92, 255, 0.16); color: #cfc6ff; border-radius: 0.3rem; }
pre code { padding: 0; background: none; color: inherit; }
.md-code {
  margin: 1.2rem 0;
  overflow: hidden;
  background: #0b1030;
  border: 1px solid rgba(139, 147, 196, 0.22);
  border-radius: 0.75rem;
}
.md-code pre { margin: 0; border: none; border-radius: 0; }
.md-code-head { padding: 0.45rem 1.1rem; border-bottom: 1px solid rgba(139, 147, 196, 0.2); }
.md-code-lang { font: 0.72rem/1.5 ui-monospace, "SF Mono", Menlo, Consolas, monospace; color: #8b93c4; }
table { border-collapse: collapse; margin: 1.4rem 0; font-size: 0.95rem; }
th { background: rgba(124, 92, 255, 0.14); color: #ffffff; }
th, td { padding: 0.55rem 0.9rem; border: 1px solid rgba(139, 147, 196, 0.25); text-align: left; vertical-align: top; }
blockquote {
  margin: 1.4rem 0;
  padding: 0.7rem 1.1rem;
  border-left: 3px solid #ffd60a;
  border-radius: 0 0.6rem 0.6rem 0;
  background: rgba(255, 214, 10, 0.06);
  color: #b6bde2;
}
blockquote p { margin: 0.3rem 0; }
.image-alt { color: #8b93c4; font-style: italic; }
/* Diagrams: white panels on the dark page, whatever theme drew them. */
.diagram {
  margin: 2rem 0;
  padding: 1.3rem;
  background: #ffffff;
  border-radius: 1rem;
  overflow-x: auto;
  box-shadow: 0 24px 70px rgba(2, 4, 20, 0.55);
}
.diagram svg { max-width: 100%; height: auto; }
.colophon {
  max-width: 50rem;
  margin: 0 auto;
  padding: 1.2rem 1.5rem 2.6rem;
  display: flex;
  flex-wrap: wrap;
  gap: 0.5rem 2rem;
  justify-content: space-between;
  border-top: 1px solid rgba(139, 147, 196, 0.22);
  color: #8b93c4;
  font-size: 0.8rem;
}
/* The same document on paper. */
@media print {
  body { background: #ffffff; color: #16233f; }
  body::before { display: none; }
  h1 { background: none; color: #0c1530; -webkit-text-fill-color: #0c1530; }
  h1, h2, h3, h4, strong, th { color: #0c1530; }
  pre, .md-code { background: #f4f5fa; }
  code { background: #eceef6; color: #16233f; }
  .diagram { box-shadow: none; border: 1px solid #d8dbe8; }
  .colophon { border-top-color: #d8dbe8; }
}
`;
