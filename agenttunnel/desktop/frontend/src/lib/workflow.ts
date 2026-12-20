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
  | "autopilot"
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
  /** What an autopilot decision chooses between; none means continue or stop. */
  options?: WfOption[];
};

/** One answer an autopilot decision may give. Arrows branch on it with `key.verdict == "name"`. */
export type WfOption = { name: string; meaning?: string };

/** when is a condition on the arrow (`design.risk == "high"`); the server parses it.
 * On a loop arrow it is the while-condition: the loop is taken while it holds,
 * at most maxLoops times (0 or unset means DEFAULT_MAX_LOOPS) before a human decides. */
export type WfEdge = { from: string; to: string; revise?: boolean; loop?: boolean; maxLoops?: number; when?: string };

/** The three arrows a user can draw: ordinary, a revise back from a review or
 * gate, and an explicit loop back to an earlier stage. */
export type EdgeKind = "arrow" | "revise" | "loop";

/** The loop cap a loop arrow takes when it names none. */
export const DEFAULT_MAX_LOOPS = 3;

/** edgeKind says which kind of arrow e is. */
export function edgeKind(e: WfEdge): EdgeKind {
  return e.revise ? "revise" : e.loop ? "loop" : "arrow";
}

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
  /** Set while the node waits because its loop reached the cap. */
  loopCap?: boolean;
  verdict?: string;
  winner?: string;
  vars?: Record<string, string>;
  report?: string;
  feedback?: string;
  note?: string;
  /** The artifact this node produced, and its hash in the run's ledger. */
  artifact?: string;
  artifactHash?: string;
  /** A human's decision on a gate, recorded as its own artifact; the node's artifact is unchanged. */
  decision?: string;
  decisionHash?: string;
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

const stageKinds: NodeKind[] = ["design", "plan", "implement", "review"];
const loopSources: NodeKind[] = ["design", "plan", "implement", "compare", "autopilot"];
const loopTargets: NodeKind[] = [...stageKinds, "compare"];
const executable: NodeKind[] = ["prompt", "design", "plan", "implement", "review", "compare", "human", "autopilot"];

/** Node sizes on the canvas; edges attach to the box edges. */
export const NODE_W = 168;
export const NODE_H = 64;

/** The canvas zoom floor; fitView never zooms out past it. */
export const ZOOM_MIN = 0.3;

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
  return kindLabel(kind);
}

/** kindLabel is how the canvas names a kind. */
export function kindLabel(kind: NodeKind): string {
  if (kind === "autopilot") return "AutoPilot Decision";
  return kind.charAt(0).toUpperCase() + kind.slice(1);
}

/** The answers an autopilot decision chooses between when it names none. */
export const DEFAULT_OPTIONS: WfOption[] = [{ name: "continue" }, { name: "stop" }];

/** decisionOptions are the answers an autopilot node chooses between. */
export function decisionOptions(n: WfNode): WfOption[] {
  return n.options && n.options.length > 0 ? n.options : DEFAULT_OPTIONS;
}

/** WaitingActions are the answers the run view offers a node: approve and
 * revise, a compare's winner pick, or an autopilot's option pick. */
export type WaitingActions = { approve: boolean; pick: "compare" | "autopilot" | null };

/** waitingActions says which answers a waiting node takes. A node at its loop
 * cap takes approve or revise, except an autopilot, which keeps its picks. */
export function waitingActions(n: WfNode, nr: NodeRun): WaitingActions {
  if (nr.status !== "waiting") return { approve: false, pick: null };
  const pick = n.kind === "compare" || n.kind === "autopilot" ? n.kind : null;
  const approve = n.kind === "human" || n.kind === "review" || (nr.loopCap === true && n.kind !== "autopilot");
  return { approve, pick };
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

/** setEdgeMaxLoops returns w with the loop cap on edge index set, or cleared
 * (back to DEFAULT_MAX_LOOPS) when undefined or not positive. */
export function setEdgeMaxLoops(w: Workflow, index: number, max: number | undefined): Workflow {
  return {
    ...w,
    edges: w.edges.map((e, i) => {
      if (i !== index) return e;
      const next: WfEdge = { ...e };
      if (max !== undefined && max > 0) next.maxLoops = Math.floor(max);
      else delete next.maxLoops;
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

/** connectionError says why an arrow of kind from → to would be refused, or ""
 * when it is allowed. It mirrors the per-edge rules of workflow.Validate. */
export function connectionError(w: Workflow, from: string, to: string, kind: EdgeKind): string {
  if (from === to) return "a node cannot point at itself";
  const src = w.nodes.find((n) => n.id === from);
  const dst = w.nodes.find((n) => n.id === to);
  if (!src || !dst) return "that node is gone";
  if (w.edges.some((e) => e.from === from && e.to === to && edgeKind(e) === kind)) return "already connected";
  if (kind === "revise") {
    if (src.kind !== "review" && src.kind !== "human") return "only a review or a human gate can revise";
    if (!(stageKinds.includes(dst.kind) || dst.kind === "compare")) return "a revise must point at a stage or compare";
    if (w.edges.some((e) => e.revise && e.from === from)) return "this node already has a revise edge";
    return "";
  }
  if (kind === "loop") {
    if (!loopSources.includes(src.kind)) return "only a design, plan, implement, compare or autopilot node can loop";
    if (!loopTargets.includes(dst.kind)) return "a loop must point back at a stage or compare";
    if (w.edges.some((e) => e.loop && e.from === from)) return "this node already has a loop arrow";
    if (!reaches(w, to, from)) return "a loop must point back at a node that leads here";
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
    if (loopSources.includes(src.kind) && loopTargets.includes(dst.kind)) {
      return "this arrow would close a loop; hold Alt to draw a loop arrow instead";
    }
    if (src.kind === "review" || src.kind === "human") return "this arrow would close a loop; hold Shift to draw a revise arrow instead";
    return "this arrow would close a loop";
  }
  return "";
}

/** connect returns w with the arrow added, or w unchanged when the edge is refused. */
export function connect(w: Workflow, from: string, to: string, kind: EdgeKind): Workflow {
  if (connectionError(w, from, to, kind) !== "") return w;
  const extra = kind === "revise" ? { revise: true } : kind === "loop" ? { loop: true } : {};
  return { ...w, edges: [...w.edges, { from, to, ...extra }] };
}

/** reaches reports whether an ordinary arrow path (no revise, no loop) leads from a to b. */
function reaches(w: Workflow, a: string, b: string): boolean {
  const seen = new Set<string>([a]);
  const queue = [a];
  while (queue.length > 0) {
    const cur = queue.shift() as string;
    if (cur === b) return true;
    for (const e of w.edges) {
      if (e.revise || e.loop || e.from !== cur || seen.has(e.to)) continue;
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

/** fitView is the canvas pan and zoom that frames every node inside a width × height
 * box: centred, with a margin, scaled down to fit but never up past 1:1. An empty
 * or unsized box keeps the origin view. */
export function fitView(
  nodes: { x: number; y: number }[],
  width: number,
  height: number,
): { x: number; y: number; k: number } {
  const origin = { x: 40, y: 40, k: 1 };
  if (nodes.length === 0 || width <= 0 || height <= 0) return origin;
  const margin = 24;
  const left = Math.min(...nodes.map((n) => n.x));
  const top = Math.min(...nodes.map((n) => n.y));
  const w = Math.max(...nodes.map((n) => n.x + NODE_W)) - left;
  const h = Math.max(...nodes.map((n) => n.y + NODE_H)) - top;
  const k = Math.min(1, (width - 2 * margin) / w, (height - 2 * margin) / h);
  const scale = Math.max(ZOOM_MIN, k);
  return { k: scale, x: (width - w * scale) / 2 - left * scale, y: (height - h * scale) / 2 - top * scale };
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

/** runOfThread returns the run a thread shows, when that run is in the list.
 * Rows use it to find their thread's run among the ones in flight. */
export function runOfThread(
  t: { workflowRun?: string },
  runsById: ReadonlyMap<string, WorkflowRun>,
): WorkflowRun | undefined {
  return t.workflowRun ? runsById.get(t.workflowRun) : undefined;
}

/** stepProgress counts a run's steps: its executable nodes, and how many have
 * settled as done or skipped. Failed and waiting nodes still owe their step. */
export function stepProgress(run: WorkflowRun): { done: number; total: number } {
  let done = 0;
  let total = 0;
  for (const nr of Object.values(run.nodes)) {
    total++;
    if (nr.status === "done" || nr.status === "skipped") done++;
  }
  return { done, total };
}
