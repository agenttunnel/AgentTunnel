// Excalidraw scene → mermaid flowchart. The inverse of mermaid→scene: a
// drawing is saved back as the mermaid the planner reads, so the markdown
// stays the one source of truth. Only what a flowchart can say survives;
// everything else is counted in `dropped` so a save can show what it lost.

/**
 * The slice of an Excalidraw element this converter reads. Real
 * ExcalidrawElement objects satisfy it structurally, so the canvas passes its
 * scene in without this module importing the package.
 */
export type SceneElement = {
  id: string;
  type: string;
  frameId: string | null;
  /** Not every element kind carries it; the converter does not read it. */
  containerId?: string | null;
  boundElements: readonly { id: string; type: string }[] | null;
  startBinding?: { elementId: string } | null;
  endBinding?: { elementId: string } | null;
  /** Text elements only. */
  text?: string;
  /** Frame elements only. */
  name?: string | null;
  isDeleted: boolean;
};

export type SceneConversion = {
  source: string;
  /** Live elements the flowchart cannot express, skipped in `source`. */
  dropped: number;
};

const SHAPES = new Set(["rectangle", "ellipse", "diamond"]);
const FRAMES = new Set(["frame", "magicframe"]);
// Words mermaid reads as syntax when they appear as a bare node id.
const RESERVED = new Set(["end", "graph", "flowchart", "subgraph", "style", "class", "classdef", "click", "linkstyle", "direction", "default"]);

/** Mermaid ids are derived from labels, unique within one diagram. */
class NodeIds {
  private used = new Set<string>();

  make(label: string): string {
    let base = label
      .toLowerCase()
      .replace(/[^a-z0-9]+/g, "_")
      .replace(/^_+|_+$/g, "") || "node";
    if (/^\d/.test(base)) base = `n_${base}`;
    if (RESERVED.has(base)) base = `${base}_node`;
    let id = base;
    for (let n = 2; this.used.has(id); n++) id = `${base}_${n}`;
    this.used.add(id);
    return id;
  }
}

/** Escapes a label for a quoted mermaid string or an edge label. */
function escapeLabel(text: string): string {
  return text
    .trim()
    .replace(/#/g, "#35;")
    .replace(/"/g, "#quot;")
    .replace(/\|/g, "#124;")
    .replace(/\r?\n/g, "<br>");
}

export function sceneToMermaid(elements: readonly SceneElement[]): SceneConversion {
  const live = elements.filter((e) => !e.isDeleted);
  const byId = new Map(live.map((e) => [e.id, e]));
  const ids = new NodeIds();
  let dropped = 0;

  // A shape or arrow's label is the text element it lists in boundElements.
  const labelOf = (e: SceneElement): SceneElement | undefined => {
    for (const b of e.boundElements ?? []) {
      const t = b.type === "text" ? byId.get(b.id) : undefined;
      if (t?.type === "text" && t.text?.trim()) return t;
    }
    return undefined;
  };

  const frames = new Map<string, { id: string; title: string; lines: string[] }>();
  for (const e of live) {
    if (!FRAMES.has(e.type)) continue;
    frames.set(e.id, { id: ids.make(e.name?.trim() || "group"), title: e.name?.trim() || "Group", lines: [] });
  }

  const consumed = new Set<string>();
  const nodeId = new Map<string, string>();
  const topLines: string[] = [];

  for (const e of live) {
    if (!SHAPES.has(e.type)) continue;
    const label = labelOf(e);
    if (!label) {
      dropped++;
      continue;
    }
    const id = ids.make(label.text ?? "");
    nodeId.set(e.id, id);
    consumed.add(label.id);
    const text = escapeLabel(label.text ?? "");
    const line =
      e.type === "ellipse" ? `${id}(["${text}"])` : e.type === "diamond" ? `${id}{"${text}"}` : `${id}["${text}"]`;
    const frame = e.frameId ? frames.get(e.frameId) : undefined;
    if (frame) frame.lines.push(`    ${line}`);
    else topLines.push(`  ${line}`);
  }

  const edgeLines: string[] = [];
  for (const e of live) {
    if (e.type !== "arrow") continue;
    const from = e.startBinding ? nodeId.get(e.startBinding.elementId) : undefined;
    const to = e.endBinding ? nodeId.get(e.endBinding.elementId) : undefined;
    if (!from || !to) {
      dropped++;
      continue;
    }
    const label = labelOf(e);
    if (label) {
      consumed.add(label.id);
      edgeLines.push(`  ${from} -->|"${escapeLabel(label.text ?? "")}"| ${to}`);
    } else {
      edgeLines.push(`  ${from} --> ${to}`);
    }
  }

  // Anything unhandled above is dropped: freedraw, images, lines, free text.
  for (const e of live) {
    if (SHAPES.has(e.type) || FRAMES.has(e.type) || e.type === "arrow") continue;
    if (e.type === "text" && consumed.has(e.id)) continue;
    dropped++;
  }

  const out = ["flowchart LR", ...topLines];
  for (const f of frames.values()) {
    if (f.lines.length === 0) continue;
    out.push(`  subgraph ${f.id}["${escapeLabel(f.title)}"]`, ...f.lines, "  end");
  }
  out.push(...edgeLines);
  return { source: `${out.join("\n")}\n`, dropped };
}
