import { memo, useCallback, useLayoutEffect, useMemo, useRef, useState, type PointerEvent as ReactPointerEvent } from "react";
import {
  NODE_H,
  NODE_W,
  ZOOM_MIN,
  arrowHead,
  connect,
  connectionError,
  contextNode,
  DEFAULT_MAX_LOOPS,
  edgeKind,
  DRAG_TYPE,
  edgePath,
  fitView,
  newNode,
  parseDragged,
  statusTint,
  type EdgeKind,
  type NodeKind,
  type NodeRun,
  type WfEdge,
  type WfNode,
  type Workflow,
} from "../lib/workflow";

/** The kinds a user can put on the canvas, in palette order. */
export const PALETTE: NodeKind[] = [
  "prompt",
  "design",
  "plan",
  "implement",
  "review",
  "compare",
  "human",
  "autopilot",
  "context",
  "output",
];

type View = { x: number; y: number; k: number };
type Drag =
  | { type: "pan"; sx: number; sy: number; vx: number; vy: number }
  | { type: "node"; id: string; sx: number; sy: number; nx: number; ny: number; moved: boolean }
  | { type: "wire"; from: string; kind: EdgeKind; x: number; y: number };

const ZOOM_MAX = 2.5;

/**
 * WorkflowCanvas draws one workflow as an SVG. It only reports changes: the page
 * owns the workflow and saves it. Dragging a node re-renders that node and its
 * arrows; the rest are memoized and skipped. With runStatus set, the canvas is a
 * read-only view of a run.
 */
export function WorkflowCanvas({
  workflow,
  selectedId,
  onSelect,
  onOpen,
  selectedEdge = null,
  onSelectEdge,
  onChange,
  onError,
  runStatus,
  readOnly = false,
  error,
}: {
  workflow: Workflow;
  selectedId: string | null;
  onSelect: (id: string | null) => void;
  /** A node clicked without being dragged. */
  onOpen?: (id: string) => void;
  /** The arrow selected by its index in workflow.edges, or null. */
  selectedEdge?: number | null;
  onSelectEdge?: (index: number | null) => void;
  onChange: (next: Workflow) => void;
  onError?: (message: string) => void;
  runStatus?: Record<string, NodeRun>;
  readOnly?: boolean;
  error?: string | null;
}) {
  const [view, setView] = useState<View>({ x: 40, y: 40, k: 1 });
  const [drag, setDrag] = useState<Drag | null>(null);
  // While a node moves, only its own position is live; the workflow updates on release.
  const [liveNode, setLiveNode] = useState<{ id: string; x: number; y: number } | null>(null);
  const svgRef = useRef<SVGSVGElement>(null);
  const byId = new Map(workflow.nodes.map((n) => [n.id, n]));

  // A run frames its graph in the box it sits in: on open and whenever that box
  // resizes. Keyed on the layout, not the nodes, so a status update does not
  // reset a pan or zoom the person has made.
  const layout = workflow.nodes.map((n) => `${n.id}:${n.x}:${n.y}`).join("|");
  useLayoutEffect(() => {
    const svg = svgRef.current;
    if (!readOnly || !svg) return;
    const frame = () => setView(fitView(workflow.nodes, svg.clientWidth, svg.clientHeight));
    frame();
    const ro = new ResizeObserver(frame);
    ro.observe(svg);
    return () => ro.disconnect();
  }, [readOnly, layout]);
  // Keys a compare has chosen, so the winning candidate's node can be marked.
  const winners = useMemo(
    () => new Set(Object.values(runStatus ?? {}).map((s) => s.winner).filter((w): w is string => !!w)),
    [runStatus],
  );
  const pos = (n: WfNode) => (liveNode && liveNode.id === n.id ? { x: liveNode.x, y: liveNode.y } : { x: n.x, y: n.y });

  const toWorld = useCallback(
    (clientX: number, clientY: number) => {
      const rect = svgRef.current?.getBoundingClientRect();
      const left = rect?.left ?? 0;
      const top = rect?.top ?? 0;
      return { x: (clientX - left - view.x) / view.k, y: (clientY - top - view.y) / view.k };
    },
    [view],
  );

  const onWheel = (e: React.WheelEvent) => {
    const rect = svgRef.current?.getBoundingClientRect();
    if (!rect) return;
    const mx = e.clientX - rect.left;
    const my = e.clientY - rect.top;
    setView((v) => {
      const k = Math.min(ZOOM_MAX, Math.max(ZOOM_MIN, v.k * (e.deltaY < 0 ? 1.1 : 1 / 1.1)));
      const wx = (mx - v.x) / v.k;
      const wy = (my - v.y) / v.k;
      return { k, x: mx - wx * k, y: my - wy * k };
    });
  };

  const onBackgroundDown = (e: ReactPointerEvent) => {
    onSelect(null);
    setDrag({ type: "pan", sx: e.clientX, sy: e.clientY, vx: view.x, vy: view.y });
    (e.target as Element).setPointerCapture?.(e.pointerId);
  };

  const onNodeDown = (n: WfNode, e: ReactPointerEvent) => {
    e.stopPropagation();
    onSelect(n.id);
    if (readOnly) return;
    setDrag({ type: "node", id: n.id, sx: e.clientX, sy: e.clientY, nx: n.x, ny: n.y, moved: false });
    (e.target as Element).setPointerCapture?.(e.pointerId);
  };

  const onHandleDown = (n: WfNode, e: ReactPointerEvent) => {
    e.stopPropagation();
    if (readOnly) return;
    const p = toWorld(e.clientX, e.clientY);
    const kind: EdgeKind = e.shiftKey ? "revise" : e.altKey ? "loop" : "arrow";
    setDrag({ type: "wire", from: n.id, kind, x: p.x, y: p.y });
    (e.currentTarget as Element).setPointerCapture?.(e.pointerId);
  };

  const onMove = (e: ReactPointerEvent) => {
    if (!drag) return;
    if (drag.type === "pan") {
      setView((v) => ({ ...v, x: drag.vx + (e.clientX - drag.sx), y: drag.vy + (e.clientY - drag.sy) }));
    } else if (drag.type === "node") {
      const dx = (e.clientX - drag.sx) / view.k;
      const dy = (e.clientY - drag.sy) / view.k;
      setLiveNode({ id: drag.id, x: drag.nx + dx, y: drag.ny + dy });
      if (!drag.moved && (Math.abs(dx) > 2 || Math.abs(dy) > 2)) setDrag({ ...drag, moved: true });
    } else {
      const p = toWorld(e.clientX, e.clientY);
      setDrag({ ...drag, x: p.x, y: p.y });
    }
  };

  const onUp = (e: ReactPointerEvent) => {
    if (!drag) return;
    if (drag.type === "node" && !drag.moved) onOpen?.(drag.id);
    if (drag.type === "node" && liveNode) {
      if (drag.moved) onChange({ ...workflow, nodes: workflow.nodes.map((n) => (n.id === drag.id ? { ...n, x: liveNode.x, y: liveNode.y } : n)) });
      setLiveNode(null);
    }
    if (drag.type === "wire") {
      const hit = document.elementFromPoint(e.clientX, e.clientY)?.closest("[data-node-id]");
      const to = hit?.getAttribute("data-node-id");
      if (to) {
        const why = connectionError(workflow, drag.from, to, drag.kind);
        if (why) onError?.(why);
        else onChange(connect(workflow, drag.from, to, drag.kind));
      }
    }
    setDrag(null);
  };

  const onKey = (e: React.KeyboardEvent) => {
    if (readOnly || (selectedId === null && selectedEdge === null)) return;
    if (e.key !== "Delete" && e.key !== "Backspace") return;
    e.preventDefault();
    if (selectedId === null && selectedEdge !== null) {
      onChange({ ...workflow, edges: workflow.edges.filter((_, i) => i !== selectedEdge) });
      onSelectEdge?.(null);
      return;
    }
    onChange({
      ...workflow,
      nodes: workflow.nodes.filter((n) => n.id !== selectedId),
      edges: workflow.edges.filter((ed) => ed.from !== selectedId && ed.to !== selectedId),
    });
    onSelect(null);
  };

  // A new node lands at the middle of what the canvas shows.
  const addNode = (kind: NodeKind) => {
    if (readOnly) return;
    const rect = svgRef.current?.getBoundingClientRect();
    const center = toWorld((rect?.left ?? 0) + (rect?.width ?? 600) / 2, (rect?.top ?? 0) + (rect?.height ?? 400) / 2);
    const n = newNode(workflow, kind, Math.round(center.x - NODE_W / 2), Math.round(center.y - NODE_H / 2));
    onChange({ ...workflow, nodes: [...workflow.nodes, n] });
    onSelect(n.id);
  };

  // A card dropped from the sources panel becomes a context node under the pointer.
  const onDragOver = (e: React.DragEvent) => {
    if (readOnly || !e.dataTransfer.types.includes(DRAG_TYPE)) return;
    e.preventDefault();
    e.dataTransfer.dropEffect = "copy";
  };
  const onDrop = (e: React.DragEvent) => {
    const dragged = readOnly ? null : parseDragged(e.dataTransfer.getData(DRAG_TYPE));
    if (!dragged) return;
    e.preventDefault();
    const p = toWorld(e.clientX, e.clientY);
    const n = contextNode(workflow, dragged, Math.round(p.x - NODE_W / 2), Math.round(p.y - NODE_H / 2));
    onChange({ ...workflow, nodes: [...workflow.nodes, n] });
    onSelect(n.id);
  };

  const pickEdge = useCallback(
    (i: number) => {
      onSelect(null);
      onSelectEdge?.(i);
    },
    [onSelect, onSelectEdge],
  );

  const wire = drag?.type === "wire" ? drag : null;
  const wireFrom = wire ? byId.get(wire.from) : undefined;

  return (
    <div className="wf-canvas-wrap">
      {!readOnly && (
        <div className="wf-palette" role="toolbar" aria-label="Add a node">
          {PALETTE.map((k) => (
            <button key={k} className={`wf-pal wf-kind-${k}`} onClick={() => addNode(k)}>
              {k === "autopilot" ? "autopilot decision" : k}
            </button>
          ))}
        </div>
      )}
      {error && <p className="wf-error" role="alert">{error}</p>}
      <svg
        ref={svgRef}
        className="wf-canvas"
        tabIndex={0}
        role="application"
        aria-label="Workflow canvas"
        onWheel={onWheel}
        onPointerDown={onBackgroundDown}
        onPointerMove={onMove}
        onPointerUp={onUp}
        onKeyDown={onKey}
        onDragOver={onDragOver}
        onDrop={onDrop}
      >
        <defs>
          <marker id="wf-arrow" viewBox="0 0 10 10" refX="9" refY="5" markerWidth="6" markerHeight="6" orient="auto">
            <path d="M0,0 L10,5 L0,10 z" fill="currentColor" />
          </marker>
        </defs>
        <g transform={`translate(${view.x} ${view.y}) scale(${view.k})`}>
          {workflow.edges.map((e, i) => (
            <EdgeView
              key={`${e.from}-${e.to}-${edgeKind(e)}-${i}`}
              index={i}
              edge={e}
              from={byId.get(e.from)}
              to={byId.get(e.to)}
              pos={pos}
              selected={selectedEdge === i}
              onPick={pickEdge}
            />
          ))}
          {wire && wireFrom && (
            <path
              className={`wf-edge wf-wire${wire.kind === "arrow" ? "" : ` ${wire.kind}`}`}
              d={edgePath(pos(wireFrom), { x: wire.x - NODE_W / 2, y: wire.y - NODE_H / 2 })}
            />
          )}
          {workflow.nodes.map((n) => {
            const p = pos(n);
            return (
              <NodeView
                key={n.id}
                node={n}
                x={p.x}
                y={p.y}
                selected={selectedId === n.id}
                status={runStatus?.[n.id]}
                won={winners.has(n.key)}
                onDown={onNodeDown}
                onHandleDown={onHandleDown}
                readOnly={readOnly}
              />
            );
          })}
        </g>
      </svg>
      {!readOnly && (
        <p className="wf-hint">
          Drag a node's right dot to an arrow; hold Shift for a revise arrow, Alt for a loop back to an earlier stage. Drop a card from the left to add it as context. Delete removes the selection.
        </p>
      )}
    </div>
  );
}

/** EdgeView draws one arrow and its condition. Memoized, so moving a node
 * re-renders only its arrows. The wide transparent path is the click target. */
const EdgeView = memo(function EdgeView({
  index,
  edge,
  from,
  to,
  pos,
  selected,
  onPick,
}: {
  index: number;
  edge: WfEdge;
  from: WfNode | undefined;
  to: WfNode | undefined;
  pos: (n: WfNode) => { x: number; y: number };
  selected: boolean;
  onPick: (index: number) => void;
}) {
  if (!from || !to) return null;
  const a = pos(from);
  const b = pos(to);
  const d = edgePath(a, b);
  const head = arrowHead(b);
  const mx = (a.x + NODE_W + b.x) / 2;
  const my = (a.y + b.y) / 2 + NODE_H / 2;
  const kind = edgeKind(edge);
  const cls = kind === "arrow" ? "" : ` ${kind}`;
  const label =
    kind === "loop" ? `loop ≤${edge.maxLoops || DEFAULT_MAX_LOOPS}${edge.when ? ` · ${edge.when}` : ""}` : edge.when;
  return (
    <g className={`wf-edge-g${cls}${selected ? " sel" : ""}`}>
      <path className={`wf-edge${cls}`} d={d} />
      <path
        className="wf-edge-hit"
        d={d}
        onPointerDown={(e) => {
          e.stopPropagation();
          onPick(index);
        }}
      />
      <polygon className="wf-head" points={head} />
      {label && (
        <text className="wf-edge-when" x={mx} y={my - 6} textAnchor="middle">
          <title>{label}</title>
          {label.length > 28 ? `${label.slice(0, 27)}…` : label}
        </text>
      )}
    </g>
  );
});

/** NodeView draws one node. Memoized: a change to another node does not re-render it. */
const NodeView = memo(function NodeView({
  node,
  x,
  y,
  selected,
  status,
  won,
  onDown,
  onHandleDown,
  readOnly,
}: {
  node: WfNode;
  x: number;
  y: number;
  selected: boolean;
  status: NodeRun | undefined;
  won: boolean;
  onDown: (n: WfNode, e: ReactPointerEvent) => void;
  onHandleDown: (n: WfNode, e: ReactPointerEvent) => void;
  readOnly: boolean;
}) {
  const tint = status ? statusTint(status.status) : undefined;
  return (
    <g
      className={`wf-node wf-kind-${node.kind}${selected ? " sel" : ""}${won ? " won" : ""}`}
      transform={`translate(${x} ${y})`}
      data-node-id={node.id}
      onPointerDown={(e) => onDown(node, e)}
    >
      <rect width={NODE_W} height={NODE_H} rx={8} style={tint ? { stroke: tint } : undefined} />
      <text className="wf-kind" x={10} y={18}>
        {node.kind}
        {status?.loops ? ` · loop ${status.loops}` : ""}
        {node.kind === "autopilot" && status?.verdict ? ` · ${status.verdict}` : ""}
      </text>
      <text className="wf-label" x={10} y={38}>
        {(node.label || node.key).slice(0, 22)}
      </text>
      {node.runtimes?.[0]?.harness && (
        <text className="wf-model" x={10} y={NODE_H - 10}>
          {[node.runtimes[0].harness, node.runtimes[0].model].filter(Boolean).join(" · ").slice(0, 30)}
          {node.runtimes.length > 1 ? ` +${node.runtimes.length - 1}` : ""}
        </text>
      )}
      {status && (
        <text className="wf-status" x={NODE_W - 10} y={18} textAnchor="end" style={{ fill: statusTint(status.status) }}>
          {status.status}
        </text>
      )}
      {!readOnly && node.kind !== "output" && (
        <circle className="wf-handle" cx={NODE_W} cy={NODE_H / 2} r={6} onPointerDown={(e) => onHandleDown(node, e)} />
      )}
      {selected && <rect className="wf-sel" x={-3} y={-3} width={NODE_W + 6} height={NODE_H + 6} rx={10} />}
    </g>
  );
});
