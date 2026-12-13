import { useEffect, useRef, useState, type PointerEvent as ReactPointerEvent } from "react";
import { clampScale, zoomBy } from "../lib/diagramZoom";
import { useEscapeClose } from "../lib/escape";
import { MermaidDiagram } from "./Markdown";

type Pan = { x: number; y: number };

/**
 * A diagram drawn full screen, zoomed with the wheel or the +/− buttons and
 * panned by dragging. Escape and the close button leave it. The wheel listener
 * is native because React's is passive, and a passive wheel would scroll the
 * board behind the overlay instead of zooming.
 */
export function DiagramZoom({
  source,
  title,
  onClose,
}: {
  source: string;
  title: string;
  onClose(): void;
}) {
  useEscapeClose(onClose);
  const [scale, setScale] = useState(1);
  const [pan, setPan] = useState<Pan>({ x: 0, y: 0 });
  const stage = useRef<HTMLDivElement>(null);
  const drag = useRef<{ x: number; y: number; pan: Pan } | null>(null);

  useEffect(() => {
    const el = stage.current;
    if (!el) return;
    const onWheel = (e: WheelEvent) => {
      e.preventDefault();
      setScale((s) => zoomBy(s, e.deltaY < 0 ? 1 : -1));
    };
    el.addEventListener("wheel", onWheel, { passive: false });
    return () => el.removeEventListener("wheel", onWheel);
  }, []);

  const reset = () => {
    setScale(1);
    setPan({ x: 0, y: 0 });
  };

  const onPointerDown = (e: ReactPointerEvent<HTMLDivElement>) => {
    if (e.button !== 0) return;
    e.currentTarget.setPointerCapture(e.pointerId);
    drag.current = { x: e.clientX, y: e.clientY, pan };
  };
  const onPointerMove = (e: ReactPointerEvent<HTMLDivElement>) => {
    const d = drag.current;
    if (d) setPan({ x: d.pan.x + e.clientX - d.x, y: d.pan.y + e.clientY - d.y });
  };
  const onPointerUp = (e: ReactPointerEvent<HTMLDivElement>) => {
    drag.current = null;
    if (e.currentTarget.hasPointerCapture(e.pointerId)) e.currentTarget.releasePointerCapture(e.pointerId);
  };

  const percent = Math.round(clampScale(scale) * 100);
  const busy = percent !== 100 || pan.x !== 0 || pan.y !== 0;

  return (
    <div className="dg-zoom" role="dialog" aria-modal="true" aria-label={`${title} diagram`}>
      <header className="dg-zoom-bar">
        <strong className="dg-zoom-title">{title}</strong>
        <span className="dg-zoom-stats">{percent}%</span>
        <span className="dg-zoom-actions">
          <button type="button" className="ghost sm" onClick={() => setScale((s) => zoomBy(s, -1))} aria-label="Zoom out">
            −
          </button>
          <button type="button" className="ghost sm" onClick={() => setScale((s) => zoomBy(s, 1))} aria-label="Zoom in">
            +
          </button>
          <button type="button" className="ghost sm" onClick={reset} disabled={!busy}>
            Reset
          </button>
          <button type="button" className="ghost sm" onClick={onClose}>
            Close
          </button>
        </span>
      </header>
      <div
        className="dg-zoom-stage"
        ref={stage}
        onPointerDown={onPointerDown}
        onPointerMove={onPointerMove}
        onPointerUp={onPointerUp}
        onPointerCancel={onPointerUp}
      >
        <div className="dg-zoom-canvas" style={{ transform: `translate(${pan.x}px, ${pan.y}px) scale(${scale})` }}>
          <MermaidDiagram source={source} />
        </div>
      </div>
    </div>
  );
}
