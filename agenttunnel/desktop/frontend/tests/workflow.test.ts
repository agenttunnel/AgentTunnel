// Pure tests for the workflow model: edge rules, keys, geometry and waiting counts.
// Run with: bun test tests
import { expect, test } from "bun:test";
import {
  connect,
  connectionError,
  contextNode,
  decisionOptions,
  edgePath,
  fitView,
  newNode,
  parseDragged,
  runOfThread,
  setEdgeMaxLoops,
  setEdgeWhen,
  slugify,
  statusTint,
  stepProgress,
  uniqueKey,
  waitingRuns,
  type NodeKind,
  type WfNode,
  type Workflow,
  type WorkflowRun,
  waitingActions,
} from "../src/lib/workflow";

const base = (): Workflow => ({
  name: "auth",
  nodes: [
    { id: "p", key: "prompt", kind: "prompt", x: 0, y: 0 },
    { id: "d", key: "design", kind: "design", x: 200, y: 0 },
    { id: "r", key: "review", kind: "review", x: 400, y: 0 },
    { id: "i", key: "build", kind: "implement", x: 600, y: 0 },
    { id: "o", key: "out", kind: "output", x: 800, y: 0 },
    { id: "c", key: "ctx", kind: "context", x: 0, y: 200, source: { type: "url", ref: "https://x.test" } },
  ],
  edges: [
    { from: "p", to: "d" },
    { from: "d", to: "r" },
  ],
});

test("connect adds an ordinary arrow the server would accept", () => {
  const w = connect(base(), "r", "i", "arrow");
  expect(w.edges).toContainEqual({ from: "r", to: "i" });
});

test("connect refuses what Validate refuses, with a reason", () => {
  const w = base();
  expect(connectionError(w, "d", "d", "arrow")).toContain("itself");
  expect(connectionError(w, "d", "r", "arrow")).toContain("already");
  expect(connectionError(w, "d", "p", "arrow")).toContain("prompt takes no arrows");
  expect(connectionError(w, "o", "i", "arrow")).toContain("output node has no outgoing");
  expect(connectionError(w, "c", "o", "arrow")).toContain("points only at a stage");
  expect(connectionError(w, "r", "d", "arrow")).toContain("loop");
  expect(connectionError(w, "i", "d", "revise")).toContain("only a review or a human gate");
  expect(connectionError(w, "r", "i", "revise")).toBe("");
  expect(connect(w, "i", "d", "revise")).toBe(w);
});

test("a review can have one revise edge", () => {
  const w = connect(base(), "r", "d", "revise");
  expect(w.edges.filter((e) => e.revise)).toHaveLength(1);
  expect(connectionError(w, "r", "i", "revise")).toContain("already has a revise edge");
});

test("keys are slugs and never collide", () => {
  expect(slugify("Design Review!")).toBe("design-review");
  expect(slugify("  ")).toBe("node");
  expect(slugify("2nd pass")).toBe("n-2nd-pass");
  const w = base();
  expect(uniqueKey(w, "design")).toBe("design-2");
  expect(uniqueKey(w, "task")).toBe("task-2");
  const n = newNode(w, "design", 10, 20);
  expect(n.key).toBe("design-2");
  expect(newNode(w, "review", 0, 0).maxLoops).toBe(3);
});

test("edgePath is a cubic from the right of a to the left of b", () => {
  const d = edgePath({ x: 0, y: 0 }, { x: 300, y: 100 });
  expect(d.startsWith("M 168 32 C ")).toBe(true);
  expect(d.endsWith(" 300 132")).toBe(true);
});

test("status tints name a theme variable for every status", () => {
  for (const s of ["running", "waiting", "done", "failed", "skipped", "stopped", "pending"]) {
    expect(statusTint(s)).toMatch(/^var\(--/);
  }
});

test("waiting runs count only active runs that need a human", () => {
  const run = (status: WorkflowRun["status"], node: string): WorkflowRun =>
    ({ id: status + node, status, nodes: { g: { status: node as never } }, task: "", workflowId: "", def: base(), startedAt: "" }) as WorkflowRun;
  expect(waitingRuns([run("active", "waiting"), run("active", "running"), run("done", "waiting"), run("active", "failed")])).toBe(2);
});

test("step progress counts settled steps of a run's executable nodes", () => {
  const run = (nodes: Record<string, { status: string }>): WorkflowRun =>
    ({ id: "r", status: "active", nodes: nodes as never, task: "", workflowId: "", def: base(), startedAt: "" }) as WorkflowRun;
  expect(stepProgress(run({ p: { status: "done" }, d: { status: "running" }, r: { status: "pending" }, i: { status: "skipped" }, o: { status: "" } }))).toEqual({ done: 2, total: 5 });
  expect(stepProgress(run({}))).toEqual({ done: 0, total: 0 });
});

test("a thread's run is the one its id names, when it is in flight", () => {
  const run = (id: string): WorkflowRun =>
    ({ id, status: "active", nodes: {}, task: "", workflowId: "", def: base(), startedAt: "" }) as WorkflowRun;
  const runsById = new Map([["run-1", run("run-1")], ["run-2", run("run-2")]]);
  expect(runOfThread({ workflowRun: "run-1" }, runsById)?.id).toBe("run-1");
  expect(runOfThread({ workflowRun: "run-gone" }, runsById)).toBeUndefined();
  expect(runOfThread({}, runsById)).toBeUndefined();
});

test("setEdgeWhen sets, keeps spaces while typing, and clears a blank condition", () => {
  const w = { name: "x", nodes: [], edges: [{ from: "a", to: "b" }, { from: "b", to: "c", revise: true }] };
  const set = setEdgeWhen(w, 0, 'design.risk == "high"');
  expect(set.edges[0]).toEqual({ from: "a", to: "b", when: 'design.risk == "high"' });
  expect(set.edges[1]).toEqual(w.edges[1]);
  expect(setEdgeWhen(w, 0, "x ").edges[0].when).toBe("x ");
  expect(setEdgeWhen(set, 0, "   ").edges[0]).toEqual({ from: "a", to: "b" });
  expect(w.edges[0]).toEqual({ from: "a", to: "b" });
});

test("a dragged card becomes a context node that brings its source", () => {
  const d = { source: { type: "deliverable" as const, ref: "out/turn-1.md", threadId: "th_1" }, label: "turn-1.md" };
  const n = contextNode(base(), d, 10, 20);
  expect(n.kind).toBe("context");
  expect(n.label).toBe("turn-1.md");
  expect(n.source).toEqual(d.source);
  expect([n.x, n.y]).toEqual([10, 20]);
});

test("parseDragged accepts knowledge and deliverable cards only", () => {
  expect(parseDragged(JSON.stringify({ source: { type: "knowledge", ref: "k1" }, label: "A" }))?.label).toBe("A");
  expect(parseDragged(JSON.stringify({ source: { type: "url", ref: "x" }, label: "A" }))).toBeNull();
  expect(parseDragged("")).toBeNull();
  expect(parseDragged("not json")).toBeNull();
});

test("fitView frames every node in the box without zooming past 1:1", () => {
  // Nothing to frame, or no box yet: the origin view.
  expect(fitView([], 800, 400)).toEqual({ x: 40, y: 40, k: 1 });
  expect(fitView([{ x: 0, y: 0 }], 0, 400)).toEqual({ x: 40, y: 40, k: 1 });

  // A small graph keeps its size and sits centred.
  const one = fitView([{ x: 0, y: 0 }], 800, 400);
  expect(one.k).toBe(1);
  expect(one.x).toBeCloseTo((800 - 168) / 2);
  expect(one.y).toBeCloseTo((400 - 64) / 2);

  // A wide graph scales down until its left edge sits on the margin and the right
  // edge stays inside the box.
  const wide = fitView([{ x: 0, y: 0 }, { x: 1000, y: 0 }], 600, 400);
  const w = 1000 + 168;
  expect(wide.k).toBeCloseTo((600 - 48) / w);
  expect(wide.x).toBeCloseTo(24);
  expect(wide.x + w * wide.k).toBeCloseTo(600 - 24);

  // Zoom never drops below the canvas floor.
  expect(fitView([{ x: 0, y: 0 }, { x: 10000, y: 0 }], 300, 300).k).toBe(0.3);
});

test("an autopilot decision chooses continue or stop unless it names its own options", () => {
  const w = base();
  const n = newNode(w, "autopilot", 0, 0);
  expect(n.label).toBe("AutoPilot Decision");
  expect(decisionOptions(n).map((o) => o.name)).toEqual(["continue", "stop"]);
  expect(decisionOptions({ ...n, options: [{ name: "ship" }, { name: "fix" }] }).map((o) => o.name)).toEqual(["ship", "fix"]);
  // A decision gates the run, so it joins the graph like any executable node.
  const d = w.nodes.find((x) => x.kind === "design")!;
  const withGate = { ...w, nodes: [...w.nodes, n] };
  expect(connectionError(withGate, d.id, n.id, "arrow")).toBe("");
  expect(connectionError(withGate, n.id, d.id, "revise")).toBe("only a review or a human gate can revise");
});

// A chain prompt → design → plan → implement, with a review and an autopilot hanging off implement.
const loopBase = (): Workflow => ({
  name: "loops",
  nodes: [
    { id: "p", key: "prompt", kind: "prompt", x: 0, y: 0 },
    { id: "d", key: "design", kind: "design", x: 200, y: 0 },
    { id: "l", key: "plan", kind: "plan", x: 400, y: 0 },
    { id: "i", key: "build", kind: "implement", x: 600, y: 0 },
    { id: "r", key: "review", kind: "review", x: 800, y: 0 },
    { id: "a", key: "decide", kind: "autopilot", x: 800, y: 200 },
    { id: "o", key: "out", kind: "output", x: 1000, y: 0 },
  ],
  edges: [
    { from: "p", to: "d" },
    { from: "d", to: "l" },
    { from: "l", to: "i" },
    { from: "i", to: "r" },
    { from: "i", to: "a" },
  ],
});

test("a loop arrow goes back to an earlier stage from a stage or autopilot", () => {
  const w = loopBase();
  expect(connectionError(w, "i", "d", "loop")).toBe("");
  expect(connectionError(w, "a", "l", "loop")).toBe("");
  const next = connect(w, "a", "d", "loop");
  expect(next.edges).toContainEqual({ from: "a", to: "d", loop: true });
});

test("a loop must point back, not forward", () => {
  const w = loopBase();
  expect(connectionError(w, "d", "i", "loop")).toContain("point back");
  expect(connect(w, "d", "i", "loop")).toBe(w);
});

test("a node has at most one loop arrow", () => {
  const w = connect(loopBase(), "i", "d", "loop");
  expect(connectionError(w, "i", "l", "loop")).toContain("already has a loop");
  expect(connectionError(w, "i", "d", "loop")).toContain("already connected");
});

test("reviews, prompts and outputs cannot loop, and a loop targets only a stage or compare", () => {
  const w = loopBase();
  expect(connectionError(w, "r", "d", "loop")).toContain("can loop");
  expect(connectionError(w, "p", "d", "loop")).toContain("can loop");
  expect(connectionError(w, "o", "d", "loop")).toContain("can loop");
  expect(connectionError(w, "a", "p", "loop")).toContain("must point back at a stage or compare");
  // A review is a stage: a decision downstream of it may loop back to re-review.
  const reviewed: Workflow = { ...w, edges: [...w.edges, { from: "r", to: "a" }] };
  expect(connectionError(reviewed, "a", "r", "loop")).toBe("");
});

test("a plain cycle is still refused, and loop arrows do not count as a path", () => {
  const w = loopBase();
  expect(connectionError(w, "i", "d", "arrow")).toContain("hold Alt");
  expect(connectionError(w, "r", "d", "arrow")).toContain("hold Shift");
  // With a loop i → d in place, an ordinary d → … chain is unaffected by it.
  const looped = connect(w, "i", "d", "loop");
  expect(connectionError(looped, "a", "o", "arrow")).toContain("only from a stage or compare");
  expect(connectionError(looped, "l", "o", "arrow")).toBe("");
  // A loop edge alone never makes a forward arrow look like a cycle.
  const g: Workflow = { ...w, edges: [{ from: "d", to: "l" }, { from: "l", to: "d", loop: true }] };
  expect(connectionError(g, "d", "i", "arrow")).toBe("");
  expect(connectionError(g, "i", "l", "arrow")).toBe("");
});

test("setEdgeMaxLoops sets a cap and clears it back to the default", () => {
  const w = connect(loopBase(), "i", "d", "loop");
  const at = w.edges.length - 1;
  expect(setEdgeMaxLoops(w, at, 5).edges[at].maxLoops).toBe(5);
  expect(setEdgeMaxLoops(setEdgeMaxLoops(w, at, 5), at, undefined).edges[at]).toEqual({ from: "i", to: "d", loop: true });
  expect(setEdgeMaxLoops(w, at, 0).edges[at].maxLoops).toBeUndefined();
});

test("waitingActions offers approve and revise at a loop cap, picks to an autopilot", () => {
  const at = (kind: NodeKind, loopCap?: boolean) =>
    waitingActions({ id: "x", key: "x", kind, x: 0, y: 0 } as WfNode, { status: "waiting", loopCap });
  expect(at("implement")).toEqual({ approve: false, pick: null });
  expect(at("implement", true)).toEqual({ approve: true, pick: null });
  expect(at("compare", true)).toEqual({ approve: true, pick: "compare" });
  expect(at("compare")).toEqual({ approve: false, pick: "compare" });
  expect(at("autopilot", true)).toEqual({ approve: false, pick: "autopilot" });
  expect(at("review")).toEqual({ approve: true, pick: null });
  expect(at("human")).toEqual({ approve: true, pick: null });
  expect(waitingActions({ id: "x", key: "x", kind: "human", x: 0, y: 0 } as WfNode, { status: "running" })).toEqual({
    approve: false,
    pick: null,
  });
});
