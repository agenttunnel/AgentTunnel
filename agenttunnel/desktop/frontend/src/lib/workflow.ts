// Workflow model: the wire shapes of a saved workflow and its runs, and the pure
// helpers the canvas uses to edit one. Nothing here touches React or the wire.
// connect refuses the edges the daemon's Validate would reject, so the canvas
// never draws an arrow the server then refuses.

export type NodeKind =
  | "prompt"
  | "design"
  | "plan"
  | "implement"
  | "review"
  | "compare"
  | "human"
  | "context"
  | "output";

export type LeadRuntime = { harness?: string; model?: string; variant?: string };

export type Source = { type: "knowledge" | "deliverable" | "file" | "url" | "repo"; ref?: string; threadId?: string };

export type WfNode = {
  id: string;
  key: string;
  kind: NodeKind;
  label?: string;
  x: number;
  y: number;
  prompt?: string;
  runtimes?: LeadRuntime[];
  team?: boolean;
  maxLoops?: number;
  mode?: "pick" | "merge";
  criteria?: string;
  source?: Source;
  format?: "markdown" | "html";
  instructions?: string;
};

/** when is a condition on the arrow (`design.risk == "high"`); the server parses it. */
export type WfEdge = { from: string; to: string; revise?: boolean; when?: string };

export type WfInput = { name: string; label?: string; default?: string };

export type Workflow = {
  id?: string;
  name: string;
  inputs?: WfInput[];
  nodes: WfNode[];
  edges: WfEdge[];
  updatedAt?: string;
};

export type NodeStatus = "pending" | "running" | "waiting" | "done" | "failed" | "skipped";

export type NodeRun = {
  status: NodeStatus;
  threadId?: string;
  turn?: number;
  loops?: number;
  verdict?: string;
  winner?: string;
  vars?: Record<string, string>;
  report?: string;
  feedback?: string;
  note?: string;
};

export type RunStatus = "active" | "done" | "stopped";

export type WorkflowRun = {
  id: string;
  workflowId: string;
  def: Workflow;
  projectId?: string;
  general?: boolean;
  task: string;
  inputs?: Record<string, string>;
  status: RunStatus;
  nodes: Record<string, NodeRun>;
  startedAt: string;
};

/** A saved cron entry that starts a workflow run; workflow.schedule's shape. */
export type WorkflowSchedule = {
  id: string;
  workflowId: string;
  cron: string;
  /** The task template, {{input}} refs substituted each fire. */
  task: string;
  inputs?: Record<string, string>;
  projectId?: string;
  general?: boolean;
  createdAt: string;
  /** Next fire time; zero means the schedule is broken and never fires. */
  nextAt: string;
  lastAt?: string;
  lastRunId?: string;
  lastError?: string;
};

/** The cron presets a schedule can start from; custom expressions allowed. */
export const CRON_PRESETS: { value: string; label: string }[] = [
  { value: "0 9 * * *", label: "Every morning at 9:00" },
  { value: "0 9 * * 1-5", label: "Weekdays at 9:00" },
  { value: "0 18 * * 5", label: "Fridays at 18:00" },
  { value: "0 9 * * 1", label: "Mondays at 9:00" },
  { value: "0 * * * *", label: "Every hour" },
];

/** cronSummary says what a cron expression does, covering the presets' shapes
 * by hand; anything else reads as the expression itself. Five fields only:
 * minute hour day month weekday. */
export function cronSummary(cron: string): string {
  const parts = cron.trim().split(/\s+/);
  // Only shapes cron can hold: numbers, lists, ranges, steps, wildcards.
  if (parts.length !== 5 || parts.some((p) => !/^[\d*,/-]+$/.test(p))) return `cron: ${cron}`;
  const [min, hour, day, , dow] = parts;
  const preset = CRON_PRESETS.find((p) => p.value === cron.trim());
  if (preset) return preset.label;
  const hh = (hour.length === 1 ? "0" : "") + hour;
  const mm = (min.length === 1 ? "0" : "") + min;
  const at = (h: string, m: string) => ` at ${(h.length === 1 ? "0" : "") + h}:${(m.length === 1 ? "0" : "") + m}`;
  const when =
    dow === "*" ? "" : dow === "1-5" ? " on weekdays" : dow === "6,0" || dow === "0,6" ? " on weekends" : ` on weekday ${dow}`;
  const dayOf = day === "*" ? "" : ` on day ${day} of the month`;
  if (hour === "*") {
    const every = /^\*?\/?(\d+)/.exec(min);
    return min === "0" ? `every hour${dayOf}${when}` : `every ${every?.[1] ?? min} minutes${dayOf}${when}`;
  }
  if (min === "*") return `every hour of ${hh}:00${dayOf}${when}`;
  return `daily${at(hour, mm)}${dayOf}${when}`;
}

const stageKinds: NodeKind[] = ["design", "plan", "implement", "review"];
const executable: NodeKind[] = ["prompt", "design", "plan", "implement", "review", "compare", "human"];

/** Node sizes on the canvas; edges attach to the box edges. */
export const NODE_W = 168;
export const NODE_H = 64;

/** newNode makes a node of kind at (x, y) with a fresh id and a key that no
 * existing node of w uses. */
export function newNode(w: Workflow, kind: NodeKind, x: number, y: number): WfNode {
  const id = `n${Math.random().toString(36).slice(2, 10)}`;
  return { id, key: uniqueKey(w, kind), kind, label: defaultLabel(kind), x, y, ...defaults(kind) };
}

/** DRAG_TYPE tags a card dragged from the sources panel onto the canvas. */
export const DRAG_TYPE = "application/x-agenttunnel-wf-source";

/** A card dragged from the sources panel: the context it brings and its title. */
export type DraggedSource = { source: Source; label: string };

/** parseDragged reads what the sources panel put on a drag, or null for any other drop. */
export function parseDragged(raw: string): DraggedSource | null {
  try {
    const d = JSON.parse(raw) as DraggedSource;
    return d?.source && (d.source.type === "knowledge" || d.source.type === "deliverable") ? d : null;
  } catch {
    return null;
  }
}

/** contextNode makes a context node at (x, y) that brings in a dragged card. */
export function contextNode(w: Workflow, d: DraggedSource, x: number, y: number): WfNode {
  return { ...newNode(w, "context", x, y), label: d.label, source: d.source };
}

function defaults(kind: NodeKind): Partial<WfNode> {
  switch (kind) {
    case "review":
      return { maxLoops: 3 };
    case "compare":
      return { mode: "pick" };
    case "context":
      return { source: { type: "knowledge" } };
    case "output":
      return { format: "markdown" };
    case "prompt":
      return { prompt: "{{task}}" };
    default:
      return {};
  }
}

function defaultLabel(kind: NodeKind): string {
  return kind.charAt(0).toUpperCase() + kind.slice(1);
}

/** slugify turns a label into a key: lowercase letters, digits and dashes. */
export function slugify(label: string): string {
  const s = label
    .toLowerCase()
    .replace(/[^a-z0-9]+/g, "-")
    .replace(/^-+|-+$/g, "");
  if (s === "") return "node";
  return /^[a-z]/.test(s) ? s : `n-${s}`;
}

/** setEdgeWhen returns w with the condition on edge index set, or cleared when blank. */
export function setEdgeWhen(w: Workflow, index: number, when: string): Workflow {
  return {
    ...w,
    edges: w.edges.map((e, i) => {
      if (i !== index) return e;
      const next: WfEdge = { ...e };
      if (when.trim()) next.when = when;
      else delete next.when;
      return next;
    }),
  };
}

/** uniqueKey returns base, or base-2, base-3, … when w already uses it. Reserved
 * keys (task, input) are never handed out. */
export function uniqueKey(w: Workflow, base: string): string {
  const taken = new Set(w.nodes.map((n) => n.key));
  const root = slugify(base);
  if (!taken.has(root) && root !== "task" && root !== "input") return root;
  for (let i = 2; ; i++) {
    const k = `${root}-${i}`;
    if (!taken.has(k)) return k;
  }
}

/** connectionError says why an arrow from → to would be refused, or "" when it
 * is allowed. It mirrors the per-edge rules of workflow.Validate. */
export function connectionError(w: Workflow, from: string, to: string, revise: boolean): string {
  if (from === to) return "a node cannot point at itself";
  const src = w.nodes.find((n) => n.id === from);
  const dst = w.nodes.find((n) => n.id === to);
  if (!src || !dst) return "that node is gone";
  if (w.edges.some((e) => e.from === from && e.to === to && !!e.revise === revise)) return "already connected";
  if (revise) {
    if (src.kind !== "review" && src.kind !== "human") return "only a review or a human gate can revise";
    if (!(stageKinds.includes(dst.kind) || dst.kind === "compare")) return "a revise must point at a stage or compare";
    if (w.edges.some((e) => e.revise && e.from === from)) return "this node already has a revise edge";
    return "";
  }
  if (dst.kind === "prompt") return "the prompt takes no arrows";
  if (dst.kind === "context") return "a context node takes no arrows";
  if (src.kind === "output") return "an output node has no outgoing arrows";
  if (src.kind === "context" && !(stageKinds.includes(dst.kind) || dst.kind === "compare")) {
    return "a context node points only at a stage or compare";
  }
  if (dst.kind === "output" && !(stageKinds.includes(src.kind) || src.kind === "compare")) {
    return "an output node takes arrows only from a stage or compare";
  }
  if (executable.includes(src.kind) && executable.includes(dst.kind) && reaches(w, to, from)) {
    return "this arrow would close a loop; use a revise edge instead";
  }
  return "";
}

/** connect returns w with the arrow added, or w unchanged when the edge is refused. */
export function connect(w: Workflow, from: string, to: string, revise: boolean): Workflow {
  if (connectionError(w, from, to, revise) !== "") return w;
  return { ...w, edges: [...w.edges, { from, to, ...(revise ? { revise: true } : {}) }] };
}

/** reaches reports whether an ordinary arrow path leads from a to b. */
function reaches(w: Workflow, a: string, b: string): boolean {
  const seen = new Set<string>([a]);
  const queue = [a];
  while (queue.length > 0) {
    const cur = queue.shift() as string;
    if (cur === b) return true;
    for (const e of w.edges) {
      if (e.revise || e.from !== cur || seen.has(e.to)) continue;
      seen.add(e.to);
      queue.push(e.to);
    }
  }
  return false;
}

/** edgePath is an SVG cubic path from the right edge of a to the left edge of b,
 * curving back when b sits left of a. Used for every arrow on the canvas. */
export function edgePath(a: { x: number; y: number }, b: { x: number; y: number }): string {
  const x1 = a.x + NODE_W;
  const y1 = a.y + NODE_H / 2;
  const x2 = b.x;
  const y2 = b.y + NODE_H / 2;
  const dx = Math.max(40, Math.abs(x2 - x1) / 2);
  return `M ${x1} ${y1} C ${x1 + dx} ${y1}, ${x2 - dx} ${y2}, ${x2} ${y2}`;
}

/** arrowHead is the triangle drawn at an edge's target, pointing along the curve's end. */
export function arrowHead(b: { x: number; y: number }): string {
  const x = b.x;
  const y = b.y + NODE_H / 2;
  return `${x},${y} ${x - 9},${y - 5} ${x - 9},${y + 5}`;
}

/** statusTint is the colour a node or run row takes for its status. Colours are
 * theme variables, so the canvas follows the active theme. */
export function statusTint(status: NodeStatus | RunStatus | string): string {
  switch (status) {
    case "running":
      return "var(--accent)";
    case "waiting":
      return "var(--warn)";
    case "done":
      return "var(--ok)";
    case "failed":
      return "var(--err)";
    case "skipped":
      return "var(--faint)";
    case "stopped":
      return "var(--dim)";
    default:
      return "var(--border)";
  }
}

/** waitingRuns counts the runs that need a human: at least one node waiting or failed. */
export function waitingRuns(runs: WorkflowRun[]): number {
  return runs.filter(
    (r) => r.status === "active" && Object.values(r.nodes).some((n) => n.status === "waiting" || n.status === "failed"),
  ).length;
}
