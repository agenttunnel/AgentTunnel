import { useEffect, useRef, useState, type ReactNode } from "react";

type Mermaid = typeof import("mermaid").default;

// Mermaid is large, so it loads on the first diagram and never before. Renders
// run one at a time: the library keeps global state while it lays out.
let mermaidReady: Promise<Mermaid> | undefined;
let queue: Promise<unknown> = Promise.resolve();
let nextId = 0;

function loadMermaid(): Promise<Mermaid> {
  mermaidReady ??= import("mermaid").then((m) => m.default);
  return mermaidReady;
}

/** The app's palette, read from the active theme's CSS tokens so diagrams match
 * the theme they are drawn in. */
function themeVariables() {
  const css = getComputedStyle(document.documentElement);
  const token = (name: string) => css.getPropertyValue(name).trim();
  return {
    background: token("--bg"),
    primaryColor: token("--surface-2"),
    primaryTextColor: token("--text"),
    primaryBorderColor: token("--accent"),
    secondaryColor: token("--surface-3"),
    tertiaryColor: token("--surface-1"),
    lineColor: token("--dim"),
    textColor: token("--text"),
    noteBkgColor: token("--surface-3"),
    noteTextColor: token("--text"),
    fontFamily: token("--sans"),
  };
}

function renderDiagram(source: string): Promise<string> {
  const run = async () => {
    const mermaid = await loadMermaid();
    // "strict" encodes HTML in labels and disables click handlers, so agent
    // output cannot script the page through a diagram.
    mermaid.initialize({
      startOnLoad: false,
      securityLevel: "strict",
      theme: "base",
      themeVariables: themeVariables(),
      suppressErrorRendering: true,
    });
    await mermaid.parse(source);
    const { svg } = await mermaid.render(`mermaid-${nextId++}`, source);
    return svg;
  };
  const result = queue.then(run, run);
  queue = result.catch(() => undefined);
  return result;
}

// A streaming reply changes the source on every chunk; drawing waits until it
// has been still for this long.
const SETTLE_MS = 350;

/**
 * MermaidDiagram draws a ```mermaid fence as SVG. While the diagram is loading
 * or being written it shows a placeholder; a diagram mermaid cannot parse shows
 * `fallback`, the fence as ordinary code.
 */
export function MermaidDiagram({ source, fallback }: { source: string; fallback: ReactNode }) {
  const [state, setState] = useState<{ svg: string } | "failed" | null>(null);
  const latest = useRef(source);
  latest.current = source;

  useEffect(() => {
    const timer = window.setTimeout(() => {
      renderDiagram(source).then(
        (svg) => latest.current === source && setState({ svg }),
        () => latest.current === source && setState("failed"),
      );
    }, SETTLE_MS);
    return () => window.clearTimeout(timer);
  }, [source]);

  if (state === "failed") return <>{fallback}</>;
  if (!state) return <div className="md-diagram md-diagram-pending">Drawing diagram…</div>;
  return <div className="md-diagram" role="img" aria-label="Diagram" dangerouslySetInnerHTML={{ __html: state.svg }} />;
}
