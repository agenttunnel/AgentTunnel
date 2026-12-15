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
 * ```mermaid fence drawn to SVG and inlined. The file is unbranded and has no
 * scripts, no remote fonts or images, and one fixed stylesheet: black, white and
 * red, diagrams on white panels that expand to fill the window when clicked (a
 * checkbox toggle, so no script), and a print palette of the same document on white.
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
    `<header class="mast"><span class="kind">Design document</span><span>${exportDate()}</span></header>`,
    `<main>${parts.join("\n")}</main>`,
    '<footer class="colophon">',
    `<span>${escapeHtml(title)}</span>`,
    `<span>${diagrams} ${diagrams === 1 ? "diagram" : "diagrams"} · exported ${exportDate()}</span>`,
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
    // Pinned to the light theme: diagrams sit on white panels whatever theme is open.
    // The label's checkbox expands the panel to the whole window, and back.
    const svg = await renderMermaid(source, "default");
    return `<figure class="diagram"><label><input type="checkbox" class="zoom" aria-label="Expand diagram"><span class="frame">${svg}</span><span class="hint" aria-hidden="true"></span></label></figure>`;
  } catch {
    return `<pre>${escapeHtml(source)}</pre>`;
  }
}

function escapeHtml(text: string): string {
  return text.replace(/[&<>"']/g, (c) => ESCAPES[c]);
}

const ESCAPES: Record<string, string> = { "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;", "'": "&#39;" };

const STYLE = `
:root {
  color-scheme: dark;
  --red: #ff2a3d;
  --red-deep: #c8102e;
  --ink: #0a0a0a;
  --panel: #141414;
  --line: #262626;
  --text: #f5f5f5;
  --dim: #a3a3a3;
  --mono: ui-monospace, "SF Mono", "JetBrains Mono", Menlo, Consolas, monospace;
}
* { box-sizing: border-box; }
body {
  margin: 0;
  background: var(--ink);
  color: var(--text);
  font: 16px/1.7 "Inter", ui-sans-serif, system-ui, -apple-system, "Segoe UI", Roboto, sans-serif;
  -webkit-font-smoothing: antialiased;
}
/* A red glow from the top edge and a fine grid, fading out down the page. */
body::before {
  content: "";
  position: fixed;
  inset: 0;
  z-index: -1;
  background:
    radial-gradient(48rem 22rem at 50% -8rem, rgba(255, 42, 61, 0.22), transparent 70%),
    linear-gradient(rgba(255, 255, 255, 0.035) 1px, transparent 1px) 0 0 / 100% 3rem,
    linear-gradient(90deg, rgba(255, 255, 255, 0.035) 1px, transparent 1px) 0 0 / 3rem 100%;
  -webkit-mask-image: linear-gradient(#000, transparent 70%);
  mask-image: linear-gradient(#000, transparent 70%);
}
body:has(.zoom:checked) { overflow: hidden; }
::selection { background: var(--red); color: #ffffff; }
main { max-width: 48rem; margin: 0 auto; padding: 2rem 1.5rem 4rem; }
.mast {
  max-width: 48rem;
  margin: 0 auto;
  padding: 1.5rem 1.5rem 0;
  display: flex;
  align-items: center;
  justify-content: space-between;
  font: 600 0.7rem/1 var(--mono);
  letter-spacing: 0.14em;
  text-transform: uppercase;
  color: var(--dim);
}
.mast .kind {
  display: inline-flex;
  align-items: center;
  gap: 0.55rem;
  padding: 0.45rem 0.75rem;
  border: 1px solid var(--line);
  border-radius: 999px;
  background: rgba(255, 255, 255, 0.03);
  color: var(--text);
}
.mast .kind::before {
  content: "";
  width: 0.45rem;
  height: 0.45rem;
  border-radius: 50%;
  background: var(--red);
  box-shadow: 0 0 0.6rem var(--red);
}
h1, h2, h3, h4 { line-height: 1.12; letter-spacing: -0.025em; color: #ffffff; }
h1 {
  margin: 2.6rem 0 1.4rem;
  padding-bottom: 1.4rem;
  font-size: clamp(2.3rem, 6vw, 3.6rem);
  font-weight: 800;
  letter-spacing: -0.04em;
  border-bottom: 1px solid var(--line);
  background: linear-gradient(var(--red), var(--red)) left bottom / 4rem 3px no-repeat;
}
h2 { margin-top: 3.6rem; font-size: 1.6rem; font-weight: 750; }
h2::before {
  content: "";
  display: block;
  width: 2rem;
  height: 3px;
  margin-bottom: 0.9rem;
  border-radius: 2px;
  background: var(--red);
}
h3 { margin-top: 2.2rem; font-size: 1.2rem; font-weight: 700; }
h4 { font-size: 1rem; font-weight: 700; color: var(--dim); text-transform: uppercase; letter-spacing: 0.06em; }
p { margin: 1rem 0; }
a { color: var(--red); text-underline-offset: 0.2em; }
ul, ol { padding-left: 1.4rem; }
li { margin: 0.4rem 0; }
li::marker { color: var(--red); }
strong { color: #ffffff; font-weight: 650; }
hr { border: none; border-top: 1px solid var(--line); margin: 3rem 0; }
pre, code { font: 0.83rem/1.65 var(--mono); }
pre {
  padding: 1rem 1.15rem;
  overflow: auto;
  background: var(--panel);
  border: 1px solid var(--line);
  border-radius: 0.8rem;
}
code { padding: 0.12em 0.4em; background: rgba(255, 42, 61, 0.12); color: #ffb3ba; border-radius: 0.35rem; }
pre code { padding: 0; background: none; color: inherit; }
.md-code {
  margin: 1.3rem 0;
  overflow: hidden;
  background: var(--panel);
  border: 1px solid var(--line);
  border-radius: 0.8rem;
}
.md-code pre { margin: 0; border: none; border-radius: 0; }
.md-code-head {
  display: flex;
  align-items: center;
  gap: 0.5rem;
  padding: 0.5rem 1.15rem;
  border-bottom: 1px solid var(--line);
}
.md-code-head::before {
  content: "";
  width: 0.4rem;
  height: 0.4rem;
  border-radius: 50%;
  background: var(--red);
}
.md-code-lang { font: 0.7rem/1.5 var(--mono); letter-spacing: 0.08em; text-transform: uppercase; color: var(--dim); }
/* Highlighted code: greys and white, with red for keywords. */
.hljs-keyword, .hljs-built_in, .hljs-selector-tag, .hljs-literal { color: var(--red); }
.hljs-string, .hljs-attr, .hljs-number { color: #ffffff; }
.hljs-comment, .hljs-meta { color: #737373; font-style: italic; }
.hljs-title, .hljs-type, .hljs-function { color: #ffb3ba; }
table { width: 100%; border-collapse: separate; border-spacing: 0; margin: 1.5rem 0; font-size: 0.94rem; border: 1px solid var(--line); border-radius: 0.8rem; overflow: hidden; }
th { background: var(--panel); color: #ffffff; font-weight: 650; border-bottom: 2px solid var(--red); }
th, td { padding: 0.6rem 0.95rem; text-align: left; vertical-align: top; }
td { border-top: 1px solid var(--line); }
th + th, td + td { border-left: 1px solid var(--line); }
blockquote {
  margin: 1.5rem 0;
  padding: 0.8rem 1.2rem;
  border-left: 3px solid var(--red);
  border-radius: 0 0.7rem 0.7rem 0;
  background: rgba(255, 42, 61, 0.06);
  color: #d4d4d4;
}
blockquote p { margin: 0.3rem 0; }
.image-alt { color: var(--dim); font-style: italic; }
/* Diagrams: white panels on the black page. Clicking one checks its box, which
   lifts the panel into a full-window view; clicking again puts it back. */
.diagram { margin: 2.2rem 0; }
.diagram label { position: relative; display: block; cursor: zoom-in; }
.zoom { position: absolute; opacity: 0; pointer-events: none; }
.frame {
  display: block;
  padding: 1.4rem;
  overflow-x: auto;
  background: #ffffff;
  border-radius: 1rem;
  box-shadow: 0 0 0 1px var(--line), 0 30px 80px rgba(0, 0, 0, 0.6);
  transition: box-shadow 0.15s ease;
}
.frame svg { display: block; max-width: 100%; height: auto; margin: 0 auto; }
.diagram label:hover .frame, .zoom:focus-visible ~ .frame { box-shadow: 0 0 0 2px var(--red), 0 30px 80px rgba(0, 0, 0, 0.6); }
.hint {
  position: absolute;
  top: 0.75rem;
  right: 0.75rem;
  padding: 0.3rem 0.65rem;
  border-radius: 999px;
  background: var(--ink);
  color: #ffffff;
  font: 600 0.66rem/1 var(--mono);
  letter-spacing: 0.1em;
  text-transform: uppercase;
  opacity: 0;
  transition: opacity 0.15s ease;
}
.diagram label:hover .hint, .zoom:focus-visible ~ .hint { opacity: 1; }
.zoom:checked ~ .frame {
  position: fixed;
  inset: 0;
  z-index: 100;
  padding: clamp(1rem, 4vw, 3rem);
  overflow: auto;
  border-radius: 0;
  background: rgba(10, 10, 10, 0.94);
  box-shadow: none;
  cursor: zoom-out;
}
.zoom:checked ~ .frame svg {
  width: 100%;
  height: 100%;
  max-width: none !important;
  padding: clamp(1rem, 3vw, 2.5rem);
  background: #ffffff;
  border-radius: 1rem;
  box-sizing: border-box;
}
.zoom:checked ~ .hint { position: fixed; z-index: 101; top: 1.2rem; right: 1.2rem; opacity: 1; background: var(--red); }
.hint::before { content: "Expand ⤢"; }
.zoom:checked ~ .hint::before { content: "Close ×"; }
.colophon {
  max-width: 48rem;
  margin: 0 auto;
  padding: 1.3rem 1.5rem 2.8rem;
  display: flex;
  flex-wrap: wrap;
  gap: 0.5rem 2rem;
  justify-content: space-between;
  border-top: 1px solid var(--line);
  color: var(--dim);
  font: 0.74rem/1.6 var(--mono);
  letter-spacing: 0.04em;
}
.colophon span:first-child { color: var(--text); }
/* The same document on paper: black on white, red kept for accents. */
@media print {
  :root { --line: #d4d4d4; --panel: #f5f5f5; --dim: #525252; --text: #0a0a0a; }
  body { background: #ffffff; color: #0a0a0a; }
  body::before, .hint { display: none; }
  h1, h2, h3, h4, strong, th { color: #0a0a0a; }
  code { background: #f5f5f5; color: var(--red-deep); }
  .hljs-string, .hljs-attr, .hljs-number { color: #0a0a0a; }
  .mast .kind { background: none; }
  .frame { box-shadow: none; border: 1px solid var(--line); }
}
@media (prefers-reduced-motion: reduce) { * { transition: none !important; } }
`;
