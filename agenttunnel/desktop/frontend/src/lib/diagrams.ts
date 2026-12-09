// The diagrams inside a plan: its ```mermaid fences, each titled by the
// heading above it. The plan text stays the one source of truth; an edit
// rewrites a fence in place and saves the whole plan back.

export type Diagram = {
  title: string;
  /** The mermaid source between the fences. */
  source: string;
  /** Offsets of the source in the plan, for an in-place rewrite. */
  start: number;
  end: number;
};

/** A ```mermaid fence through its closing fence; group 1 is the source. */
export const MERMAID_FENCE = /^```mermaid[^\n]*\n([\s\S]*?)^```[ \t]*$/gm;
const HEADING = /^#{1,6}[ \t]+(.+?)[ \t#]*$/gm;

export function diagramsOf(plan: string): Diagram[] {
  const out: Diagram[] = [];
  for (const m of plan.matchAll(MERMAID_FENCE)) {
    const start = (m.index ?? 0) + m[0].indexOf("\n") + 1;
    let title = "";
    for (const h of plan.slice(0, m.index).matchAll(HEADING)) title = h[1];
    out.push({ title: title || `Diagram ${out.length + 1}`, source: m[1].replace(/\n$/, ""), start, end: start + m[1].length });
  }
  return out;
}

/** The plan with one diagram's source replaced. */
export function replaceDiagram(plan: string, d: Diagram, source: string): string {
  return plan.slice(0, d.start) + source.replace(/\n*$/, "\n") + plan.slice(d.end);
}

/**
 * The plan with a new diagram at the end of its Architecture section. A plan
 * without one gets the section before Steps, or at the end.
 */
export function addDiagram(plan: string, title: string, source: string): string {
  const block = `### ${title}\n\`\`\`mermaid\n${source.replace(/\n*$/, "")}\n\`\`\`\n`;
  const arch = /^## Architecture[ \t]*$/m.exec(plan);
  if (arch) {
    const rest = plan.slice(arch.index + arch[0].length);
    const next = /^## /m.exec(rest);
    const at = next ? arch.index + arch[0].length + next.index : plan.length;
    return `${plan.slice(0, at).replace(/\n*$/, "")}\n\n${block}\n${plan.slice(at)}`.replace(/\n+$/, "\n");
  }
  const steps = /^## Steps[ \t]*$/m.exec(plan);
  const section = `## Architecture\n\n${block}\n`;
  if (steps) return plan.slice(0, steps.index) + section + plan.slice(steps.index);
  return `${plan.replace(/\n*$/, "")}\n\n${section}`;
}

export type DiagramKind = { id: string; label: string; template: string };

/** Starting points for a hand-drawn diagram, one per kind the planner draws. */
export const DIAGRAM_KINDS: DiagramKind[] = [
  {
    id: "components",
    label: "Components",
    template:
      "flowchart LR\n  classDef added stroke-width:3px\n  classDef changed stroke-dasharray:4 3\n  client[Client] --> api[API]:::changed\n  api --> store[(Store)]\n  api --> cache[Cache]:::added",
  },
  {
    id: "sequence",
    label: "Sequence",
    template: "sequenceDiagram\n  participant C as Client\n  participant A as API\n  C->>A: request\n  A-->>C: response",
  },
  {
    id: "data",
    label: "Data model",
    template: "erDiagram\n  PROJECT ||--o{ THREAD : has\n  THREAD {\n    string id\n    string title\n  }",
  },
  {
    id: "states",
    label: "States",
    template: "stateDiagram-v2\n  [*] --> Idle\n  Idle --> Running: start\n  Running --> Idle: done",
  },
  {
    id: "types",
    label: "Types",
    template: "classDiagram\n  class Store {\n    +Get(id) Item\n  }\n  class Cache\n  Store <|-- Cache",
  },
];
