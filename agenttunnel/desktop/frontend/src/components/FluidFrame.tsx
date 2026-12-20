import { createContext, useEffect, useRef, useState } from "react";

/** FluidUIContext is on when the experimental fluid UI setting is: ```fluid
 * fences render as pages. Off, they stay code blocks like any other fence. */
export const FluidUIContext = createContext(false);

// Streamed text re-renders the block on every chunk; reload the page only after a pause.
const SETTLE_MS = 250;
const MIN_HEIGHT = 48;
const MAX_HEIGHT = 1200;

// The theme colours an agent is told it can use. Read when a page is built, so
// it matches the theme that was active then.
const THEME_VARS = ["--bg", "--text", "--dim", "--faint", "--accent", "--border", "--ok", "--warn", "--err", "--agent"];

// No network at all: inline style and script, data: images and fonts only.
export const CSP =
  "default-src 'none'; style-src 'unsafe-inline'; script-src 'unsafe-inline'; img-src data: blob:; font-src data:; media-src data: blob:";

// Reports the page's height to the transcript and keeps link clicks from
// navigating the frame away from the agent's page.
const FRAME_SCRIPT = `(() => {
  const post = () => parent.postMessage({ fluidHeight: document.documentElement.scrollHeight }, "*");
  new ResizeObserver(post).observe(document.documentElement);
  addEventListener("load", post);
  addEventListener("click", (e) => {
    const a = e.target instanceof Element && e.target.closest("a[href]");
    if (a && !a.getAttribute("href").startsWith("#")) e.preventDefault();
  });
})();`;

function pageFor(source: string): string {
  const root = getComputedStyle(document.documentElement);
  const vars = THEME_VARS.map((v) => `${v}:${root.getPropertyValue(v).trim()};`).join("");
  // solarized-light is the only light theme; every other one is dark.
  const scheme = document.documentElement.dataset.theme === "solarized-light" ? "light" : "dark";
  const font = getComputedStyle(document.body).fontFamily.replace(/</g, "");
  return (
    `<!doctype html><html><head><meta charset="utf-8">` +
    `<meta http-equiv="Content-Security-Policy" content="${CSP}">` +
    `<style>:root{color-scheme:${scheme};${vars}}*{box-sizing:border-box}` +
    `html,body{margin:0;background:transparent;color:var(--text);font:13px/1.5 ${font}}body{padding:12px;overflow-x:auto}</style>` +
    `<script>${FRAME_SCRIPT}</script></head><body>${source}</body></html>`
  );
}

/**
 * FluidFrame renders an agent's ```fluid fence as a live HTML page. The page runs
 * in a sandboxed frame with scripts but no same-origin access, so it cannot read
 * the app, its storage, or the daemon token, and its CSP blocks every network
 * request. The frame grows to its content up to MAX_HEIGHT, then scrolls.
 */
export function FluidFrame({ source }: { source: string }) {
  const ref = useRef<HTMLIFrameElement>(null);
  const [page, setPage] = useState<string>();
  const [height, setHeight] = useState(MIN_HEIGHT);

  useEffect(() => {
    const timer = window.setTimeout(() => setPage(pageFor(source)), SETTLE_MS);
    return () => window.clearTimeout(timer);
  }, [source]);

  useEffect(() => {
    const onMessage = (e: MessageEvent) => {
      if (e.source !== ref.current?.contentWindow) return;
      const h = Number((e.data as { fluidHeight?: unknown } | null)?.fluidHeight);
      if (Number.isFinite(h)) setHeight(Math.min(MAX_HEIGHT, Math.max(MIN_HEIGHT, Math.ceil(h))));
    };
    window.addEventListener("message", onMessage);
    return () => window.removeEventListener("message", onMessage);
  }, []);

  if (page === undefined) return <pre className="md-fluid-source">{source}</pre>;
  return (
    <iframe
      ref={ref}
      className="md-fluid"
      title="Agent page"
      sandbox="allow-scripts"
      loading="lazy"
      srcDoc={page}
      style={{ height }}
    />
  );
}

const DOCTYPE = /^\s*<!doctype[^>]*>/i;

/** htmlWithCsp puts the CSP meta, and any extra head markup, into a document right after its doctype, or first when there is none. */
export function htmlWithCsp(html: string, csp: string = CSP, extra = ""): string {
  const meta = `<meta http-equiv="Content-Security-Policy" content="${csp}">${extra}`;
  const doctype = DOCTYPE.exec(html)?.[0] ?? "";
  return doctype + meta + html.slice(doctype.length);
}

/**
 * HtmlDocumentFrame shows a whole HTML document an agent saved as a deliverable.
 * It gets the same sandbox and CSP as a fluid page, but the document is its own:
 * the CSP goes right after its doctype, so the doctype stays first and the page
 * keeps its standards mode.
 */
export function HtmlDocumentFrame({ html }: { html: string }) {
  return <iframe className="md-fluid dv-html" title="Deliverable" sandbox="allow-scripts" srcDoc={htmlWithCsp(html)} />;
}

/** ARTIFACT_CSP allows styles and images inline, and nothing that runs or loads over the network. */
export const ARTIFACT_CSP = "default-src 'none'; style-src 'unsafe-inline'; img-src data: blob:; font-src data:";

/**
 * ArtifactHtmlFrame shows an artifact's HTML view. The frame has an empty sandbox, so
 * scripts never run and the page cannot navigate the app, open windows, or read
 * anything. Links target a new window, which an empty sandbox blocks, so a click
 * does nothing. The script-enabled frames above are for agent pages and deliverables only.
 */
export function ArtifactHtmlFrame({ html }: { html: string }) {
  return (
    <iframe
      className="md-fluid dv-html"
      title="Artifact"
      sandbox=""
      srcDoc={htmlWithCsp(html, ARTIFACT_CSP, '<base target="_blank">')}
    />
  );
}
