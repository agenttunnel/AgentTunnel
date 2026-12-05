// A plan's diagrams are its mermaid fences; edits rewrite them in place.
// Run with: npm test (bun test tests, no extra dependencies).
import { expect, test } from "bun:test";
import { addDiagram, diagramsOf, replaceDiagram } from "../src/lib/planDiagrams";

const plan = [
  "# Cache the index",
  "## Approach",
  "Add a cache.",
  "## Architecture",
  "### Components",
  "```mermaid",
  "flowchart LR",
  "  a --> b",
  "```",
  "### Request flow",
  "```mermaid",
  "sequenceDiagram",
  "  A->>B: get",
  "```",
  "## Steps",
  "1. Add it.",
  "```go",
  "func x() {}",
  "```",
  "",
].join("\n");

test("diagrams are the mermaid fences, titled by the heading above", () => {
  const ds = diagramsOf(plan);
  expect(ds.map((d) => [d.title, d.source])).toEqual([
    ["Components", "flowchart LR\n  a --> b"],
    ["Request flow", "sequenceDiagram\n  A->>B: get"],
  ]);
});

test("replacing a diagram touches only its source", () => {
  const [, flow] = diagramsOf(plan);
  const next = replaceDiagram(plan, flow, "sequenceDiagram\n  A->>C: get");
  expect(next).toBe(plan.replace("A->>B: get", "A->>C: get"));
  expect(diagramsOf(next)[0].source).toBe("flowchart LR\n  a --> b");
});

test("a new diagram lands at the end of Architecture, before Steps", () => {
  const next = addDiagram(plan, "States", "stateDiagram-v2\n  [*] --> A");
  const ds = diagramsOf(next);
  expect(ds.map((d) => d.title)).toEqual(["Components", "Request flow", "States"]);
  expect(next.indexOf("### States")).toBeLessThan(next.indexOf("## Steps"));
  expect(next.indexOf("### States")).toBeGreaterThan(next.indexOf("### Request flow"));
});

test("a plan without Architecture gets the section before Steps", () => {
  const next = addDiagram("# P\n## Steps\n1. x\n", "Components", "flowchart LR\n  a");
  expect(next).toBe("# P\n## Architecture\n\n### Components\n```mermaid\nflowchart LR\n  a\n```\n\n## Steps\n1. x\n");
  expect(diagramsOf(addDiagram("# P", "C", "flowchart LR")).length).toBe(1);
});
