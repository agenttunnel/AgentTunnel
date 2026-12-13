import {
  createContext,
  memo,
  useContext,
  useEffect,
  useRef,
  useState,
  type ComponentProps,
  type ReactNode,
} from "react";
import { copyText } from "../lib/clipboard";
import { FluidFrame, FluidUIContext } from "./FluidFrame";
import ReactMarkdown, { type Components, type ExtraProps } from "react-markdown";
import remarkGfm from "remark-gfm";
import rehypeHighlight from "rehype-highlight";
import {
  docPathFromHref,
  headingSlug,
  isExternalHref,
  isMarkdownFileHref,
  remarkMarkdownPaths,
} from "../lib/markdownLinks";

/**
 * DocLinkContext receives a clicked markdown file reference (the raw href, which
 * may be relative). App supplies it so every chat message can open the viewer
 * without each message being handed a callback; the viewer supplies its own to
 * resolve links against the open document's folder. Null means no viewer is
 * mounted and file links render as inert text.
 */
export const DocLinkContext = createContext<((path: string) => void) | null>(null);

type HastNode = { type: string; value?: string; children?: HastNode[]; properties?: Record<string, unknown> };

/** The plain text under a hast node, for the code block's copy button. */
function hastText(n: HastNode | undefined): string {
  if (!n) return "";
  if (n.type === "text") return n.value ?? "";
  return (n.children ?? []).map(hastText).join("");
}

type Mermaid = typeof import("mermaid").default;

// Mermaid is large, so it loads the first time a diagram appears, not with the app.
let mermaidLoad: Promise<Mermaid> | undefined;
function loadMermaid(): Promise<Mermaid> {
  mermaidLoad ??= import("mermaid").then((m) => m.default);
  return mermaidLoad;
}

let mermaidSeq = 0;
// Streamed text re-renders the block on every chunk; wait for a pause before drawing.
const MERMAID_SETTLE_MS = 250;

// mermaid keeps one global theme: initialize and render must run as a pair, so
// renders queue behind each other. An export pinned to the light theme cannot then
// swap a diagram's theme mid-render, and an on-screen render cannot swap the export's.
let mermaidQueue: Promise<unknown> = Promise.resolve();

/**
 * renderMermaid draws one mermaid source to SVG in strict mode, which sanitizes the
 * output. The theme follows the app unless a caller pins one (an export pins the
 * light theme so its drawings read on a white page).
 */
export function renderMermaid(source: string, theme?: "default" | "dark"): Promise<string> {
  const run = mermaidQueue.then(async () => {
    // mermaid's sanitizer binds to the DOM when it loads; loaded without one, it stays
    // broken for the whole process. Fail here instead, and the caller keeps the source.
    if (typeof document === "undefined") throw new Error("mermaid needs a DOM");
    const mermaid = await loadMermaid();
    // solarized-light is the only light theme; every other one is dark.
    const light = document.documentElement.dataset.theme === "solarized-light";
    mermaid.initialize({
      startOnLoad: false,
      securityLevel: "strict",
      theme: theme ?? (light ? "default" : "dark"),
    });
    return (await mermaid.render(`at-mermaid-${++mermaidSeq}`, source)).svg;
  });
  mermaidQueue = run.catch(() => undefined);
  return run;
}

/**
 * MermaidDiagram draws a ```mermaid fence as SVG. While the source is unsettled it
 * shows the source; a source that does not parse keeps showing the source with a
 * note, never a stale drawing.
 */
export function MermaidDiagram({ source }: { source: string }) {
  const [state, setState] = useState<{ svg?: string; error?: boolean }>({});
  useEffect(() => {
    let live = true;
    const timer = window.setTimeout(async () => {
      try {
        const svg = await renderMermaid(source);
        if (live) setState({ svg });
      } catch {
        if (live) setState({ error: true });
      }
    }, MERMAID_SETTLE_MS);
    return () => {
      live = false;
      window.clearTimeout(timer);
    };
  }, [source]);
  if (state.svg) return <div className="md-mermaid" dangerouslySetInnerHTML={{ __html: state.svg }} />;
  return (
    <>
      {state.error && <div className="md-mermaid-error">This diagram did not parse. Showing its source.</div>}
      <pre className="md-mermaid-source">{source}</pre>
    </>
  );
}

/** A fenced block: language label and copy button over a scrolling body. The
 * label reads the fence's hint; unlabeled blocks show only the button. A
 * ```mermaid fence draws a diagram in the body instead of its source, and with
 * the fluid UI on a ```fluid fence renders as a page (see FluidFrame). */
function CodeBlock({ node, children }: ComponentProps<"pre"> & ExtraProps) {
  const code = (node as HastNode | undefined)?.children?.find((c) => c.type === "element");
  const cls = code?.properties?.className;
  const lang = (Array.isArray(cls) ? cls : [])
    .map(String)
    .find((c) => c.startsWith("language-"))
    ?.slice("language-".length);
  const fluid = useContext(FluidUIContext) && lang === "fluid";
  const [state, setState] = useState<"idle" | "copied" | "failed">("idle");
  const timer = useRef<number | undefined>(undefined);
  useEffect(() => () => window.clearTimeout(timer.current), []);
  const copy = async () => {
    const ok = await copyText(hastText(code).replace(/\n$/, ""));
    window.clearTimeout(timer.current);
    setState(ok ? "copied" : "failed");
    timer.current = window.setTimeout(() => setState("idle"), ok ? 1400 : 2500);
  };
  return (
    <div className="md-code">
      <div className="md-code-head">
        {lang && <span className="md-code-lang">{lang}</span>}
        <button
          type="button"
          className={`md-code-copy${state === "idle" ? "" : ` ${state}`}`}
          onClick={() => void copy()}
          aria-label={lang ? `Copy ${lang} code` : "Copy code"}
        >
          {state === "copied" ? "Copied" : state === "failed" ? "Copy failed" : "Copy"}
        </button>
      </div>
      {lang === "mermaid" ? (
        <MermaidDiagram source={hastText(code).replace(/\n$/, "")} />
      ) : fluid ? (
        <FluidFrame source={hastText(code)} />
      ) : (
        <pre>{children}</pre>
      )}
    </div>
  );
}

const components: Components = {
  pre: CodeBlock,
  table({ children }: ComponentProps<"table"> & ExtraProps) {
    return (
      <div className="md-table-wrap">
        <table>{children}</table>
      </div>
    );
  },
  a({ href, children, title }: ComponentProps<"a"> & ExtraProps) {
    if (!href) return <span className="md-link-inert">{children}</span>;
    if (isMarkdownFileHref(href)) {
      return <FileLink href={href} title={title}>{children}</FileLink>;
    }
    if (isExternalHref(href)) return <a href={href} title={title}>{children}</a>;
    // In-document fragments and every other relative target stay inside the
    // webview. An href here would navigate the single-page app away (or, for
    // http on the dev origin, be sent out as an external link), so none is rendered.
    if (href.startsWith("#")) {
      return (
        <button
          type="button"
          className="md-file-link"
          title={title}
          onClick={(e) => scrollToHeading(e.currentTarget, href.slice(1))}
        >
          {children}
        </button>
      );
    }
    return <span className="md-link-inert" title={title ?? href}>{children}</span>;
  },
};

/** For text written by people outside this machine: an image would be fetched
 * from wherever its author pointed it, so it is offered as a link instead. */
const untrustedComponents: Components = {
  ...components,
  img({ src, alt }: ComponentProps<"img"> & ExtraProps) {
    const href = typeof src === "string" ? src : "";
    const label = alt || "image";
    return isExternalHref(href) ? <a href={href}>[{label}]</a> : <span className="md-link-inert">[{label}]</span>;
  },
};

/** scrollToHeading moves the nearest rendered document to the heading a `#fragment`
 * names. Headings match by GitHub-style slug; an unknown fragment does nothing. */
function scrollToHeading(from: Element, fragment: string) {
  let want = fragment;
  try {
    want = decodeURIComponent(fragment);
  } catch {
    // Keep the raw fragment: it will simply match no heading.
  }
  const slug = headingSlug(want);
  const root = from.closest(".md");
  if (!root) return;
  for (const h of root.querySelectorAll("h1, h2, h3, h4, h5, h6")) {
    if (headingSlug(h.textContent ?? "") === slug) {
      h.scrollIntoView({ block: "start" });
      return;
    }
  }
}

/** FileLink is a button, not an anchor: an href would be caught by the external-link
 * handler or navigate the window. */
function FileLink({ href, title, children }: { href: string; title?: string; children: ReactNode }) {
  const open = useContext(DocLinkContext);
  return (
    <button
      type="button"
      className="md-file-link"
      title={title ?? docPathFromHref(href)}
      disabled={!open}
      onClick={() => open?.(href)}
    >
      {children}
    </button>
  );
}

const remarkPlugins = [remarkGfm, remarkMarkdownPaths];
const rehypePlugins: ComponentProps<typeof ReactMarkdown>["rehypePlugins"] = [
  // Only fenced language hints highlight. Auto-detection runs a language guesser on
  // every unlabeled block, which costs too much on long documents.
  [rehypeHighlight, { detect: false, ignoreMissing: true }],
];

/**
 * Markdown renders agent output the way the agents write it — paragraphs, lists,
 * tables, inline code — with fenced code blocks syntax-highlighted. Raw HTML is
 * not enabled, so agent output cannot inject markup.
 *
 * Local .md/.markdown references (links and bare paths) render as buttons that
 * open the file in the viewer; see DocLinkContext.
 *
 * Tables are wrapped in a scroll container: a wide table scrolls instead of
 * crushing its columns. ```mermaid fences render as diagrams (see MermaidDiagram).
 * Memoized so a re-render of a message list only touches messages whose text changed.
 *
 * `untrusted` is for forge text: HTML comments and tags are dropped instead of
 * shown, images are not fetched and ```fluid fences stay code.
 */
export const Markdown = memo(function Markdown({ text, untrusted }: { text: string; untrusted?: boolean }) {
  const body = (
    <div className="md">
      <ReactMarkdown
        remarkPlugins={remarkPlugins}
        rehypePlugins={rehypePlugins}
        components={untrusted ? untrustedComponents : components}
        skipHtml={untrusted}
      >
        {text}
      </ReactMarkdown>
    </div>
  );
  // Forge text never runs as a fluid page, whatever the setting says.
  return untrusted ? <FluidUIContext.Provider value={false}>{body}</FluidUIContext.Provider> : body;
});
