// Pure tests for the workflow model: edge rules, keys, geometry and waiting counts.
// Run with: bun test tests
import { setEdgeWhen, expect, test } from "bun:test";
import {
  connect,
  connectionError,
  contextNode,
  edgePath,
  loopTargets,
  reviseEdge,
  setLoop,
  newNode,
  parseDragged,
  setEdgeWhen,
  slugify,
  statusTint,
  uniqueKey,
  waitingRuns,
  type Workflow,
  type WorkflowRun,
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
  const w = connect(base(), "r", "i", false);
  expect(w.edges).toContainEqual({ from: "r", to: "i" });
});

test("connect refuses what Validate refuses, with a reason", () => {
  const w = base();
  expect(connectionError(w, "d", "d", false)).toContain("itself");
  expect(connectionError(w, "d", "r", false)).toContain("already");
  expect(connectionError(w, "d", "p", false)).toContain("prompt takes no arrows");
  expect(connectionError(w, "o", "i", false)).toContain("output node has no outgoing");
  expect(connectionError(w, "c", "o", false)).toContain("points only at a stage");
  expect(connectionError(w, "r", "d", false)).toContain("loop");
  expect(connectionError(w, "i", "d", true)).toContain("only a review or a human gate");
  expect(connectionError(w, "r", "d", true)).toBe("");
  expect(connectionError(w, "r", "i", true)).toContain("before the review");
  expect(connect(w, "i", "d", true)).toBe(w);
});

test("a review can have one revise edge", () => {
  const w = connect(base(), "r", "d", true);
  expect(w.edges.filter((e) => e.revise)).toHaveLength(1);
  const two: Workflow = {
    ...w,
    nodes: [...w.nodes, { id: "d2", key: "design-2", kind: "design", x: 200, y: 100 }],
    edges: [...w.edges, { from: "p", to: "d2" }, { from: "d2", to: "r" }],
  };
  expect(connectionError(two, "r", "d2", true)).toContain("already has a revise edge");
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

test("a review loops back to an earlier step, and the loop can be moved or removed", () => {
  const w = base();
  expect(loopTargets(w, "r").map((n) => n.id)).toEqual(["d"]);
  expect(loopTargets(w, "d")).toEqual([]);
  const looped = setLoop(w, "r", "d");
  expect(reviseEdge(looped, "r")).toEqual({ from: "r", to: "d", revise: true });
  // Setting it again replaces the edge: a review keeps one loop.
  expect(setLoop(looped, "r", "d").edges.filter((e) => e.revise)).toHaveLength(1);
  expect(setLoop(looped, "r", "").edges.some((e) => e.revise)).toBe(false);
  // A step after the review is no loop target.
  expect(setLoop(w, "r", "i")).toEqual(w);
});
