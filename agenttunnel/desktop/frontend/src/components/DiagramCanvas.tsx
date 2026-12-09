// A mermaid flowchart drawn on an Excalidraw canvas. The mermaid text stays the
// source of truth: it is parsed into a scene when the canvas opens, and Save
// regenerates the mermaid from the scene. The confirm step shows that source
// and how many drawn elements it could not carry, before anything is saved.
import { useEffect, useRef, useState } from "react";
import type { ExcalidrawImperativeAPI } from "@excalidraw/excalidraw/types";
import { sceneToMermaid, type SceneConversion } from "../lib/sceneMermaid";
import "../styles/diagram-canvas.css";

declare global {
  interface Window {
    /** Read by Excalidraw when it loads its bundled fonts. */
    EXCALIDRAW_ASSET_PATH?: string;
  }
}

/** Excalidraw and its mermaid parser, loaded on first open, never at startup. */
type Lib = {
  Excalidraw: typeof import("@excalidraw/excalidraw").Excalidraw;
  convertToExcalidrawElements: typeof import("@excalidraw/excalidraw").convertToExcalidrawElements;
  parseMermaidToExcalidraw: typeof import("@excalidraw/mermaid-to-excalidraw").parseMermaidToExcalidraw;
};

function loadLib(): Promise<Lib> {
  // Excalidraw reads the path when it loads a font, so setting it before the first render is enough.
  window.EXCALIDRAW_ASSET_PATH = "/excalidraw-assets/";
  return Promise.all([
    import("@excalidraw/excalidraw"),
    import("@excalidraw/mermaid-to-excalidraw"),
    import("@excalidraw/excalidraw/index.css"),
  ]).then(([excalidraw, mermaid]) => ({
    Excalidraw: excalidraw.Excalidraw,
    convertToExcalidrawElements: excalidraw.convertToExcalidrawElements,
    parseMermaidToExcalidraw: mermaid.parseMermaidToExcalidraw,
  }));
}

type Scene =
  | { source: string; lib: Lib; elements: ReturnType<Lib["convertToExcalidrawElements"]> }
  | { source: string; error: string };

export type DiagramCanvasProps = {
  /** The mermaid flowchart to draw. */
  source: string;
  /** Called with the regenerated mermaid after the user confirms. */
  onSave(source: string): void | Promise<void>;
  onClose(): void;
};

export function DiagramCanvas({ source, onSave, onClose }: DiagramCanvasProps) {
  const [scene, setScene] = useState<Scene | null>(null);
  // The regenerated mermaid, awaiting the user's confirmation.
  const [review, setReview] = useState<SceneConversion | null>(null);
  const [saving, setSaving] = useState(false);
  const [failure, setFailure] = useState("");
  const api = useRef<ExcalidrawImperativeAPI | null>(null);

  useEffect(() => {
    let live = true;
    setScene(null);
    loadLib()
      .then(async (lib) => {
        const { elements } = await lib.parseMermaidToExcalidraw(source);
        return { lib, elements: lib.convertToExcalidrawElements(elements) };
      })
      .then(
        (ok) => {
          if (live) setScene({ source, ...ok });
        },
        (err: unknown) => {
          if (live) setScene({ source, error: messageOf(err) });
        },
      );
    return () => {
      live = false;
    };
  }, [source]);

  // Runs the converter on the live scene, so the user confirms exactly what will be saved.
  function prepare() {
    const elements = api.current?.getSceneElements() ?? [];
    if (!elements.some((e) => !e.isDeleted)) {
      setFailure("Draw something before saving.");
      return;
    }
    setFailure("");
    setReview(sceneToMermaid(elements));
  }

  async function confirm(mermaid: string) {
    setSaving(true);
    setFailure("");
    try {
      await onSave(mermaid);
      onClose();
    } catch (err) {
      setFailure(messageOf(err));
      setSaving(false);
    }
  }

  if (scene && "error" in scene) {
    return (
      <div className="diagram-canvas" role="dialog" aria-label="Draw diagram">
        <header>
          <span>Draw diagram</span>
          <button type="button" className="ghost sm" onClick={onClose}>
            Close
          </button>
        </header>
        <div className="md-mermaid-error">This diagram cannot be drawn: {scene.error}</div>
        <pre className="md-mermaid-source">{source}</pre>
      </div>
    );
  }

  const theme = document.documentElement.dataset.theme === "solarized-light" ? "light" : "dark";
  const Canvas = scene?.source === source ? scene.lib.Excalidraw : null;
  return (
    <div className="diagram-canvas" role="dialog" aria-label="Draw diagram">
      <header>
        <span>Draw diagram</span>
        <span className="dg-actions">
          <button type="button" className="ghost sm" onClick={onClose}>
            Cancel
          </button>
          <button type="button" className="primary sm" disabled={!Canvas || saving} onClick={prepare}>
            Save
          </button>
        </span>
      </header>
      {failure && <div className="md-mermaid-error">{failure}</div>}
      <div className="diagram-canvas-body">
        {!scene && <div className="dg-empty">Loading canvas…</div>}
        {scene && "elements" in scene && Canvas && (
          <div className="diagram-canvas-scene">
            <Canvas
              key={source}
              initialData={{ elements: scene.elements }}
              excalidrawAPI={(next) => {
                api.current = next;
              }}
              theme={theme}
            />
          </div>
        )}
        {review && (
          <div className="diagram-canvas-confirm">
            <p>
              {review.dropped > 0
                ? `${review.dropped} drawn ${review.dropped === 1 ? "element" : "elements"} cannot be saved as mermaid and will be left out.`
                : "Everything you drew is saved as mermaid."}
            </p>
            <pre className="md-mermaid-source">{review.source}</pre>
            <footer>
              <button type="button" className="ghost sm" disabled={saving} onClick={() => setReview(null)}>
                Back to canvas
              </button>
              <button type="button" className="primary sm" disabled={saving} onClick={() => void confirm(review.source)}>
                {saving ? "Saving…" : "Save diagram"}
              </button>
            </footer>
          </div>
        )}
      </div>
    </div>
  );
}

function messageOf(err: unknown): string {
  return err instanceof Error ? err.message : String(err);
}
