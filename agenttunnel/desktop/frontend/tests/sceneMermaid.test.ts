// A drawn scene becomes the mermaid flowchart the planner reads back.
// Run with: npm test (bun test tests, no extra dependencies).
import { expect, test } from "bun:test";
import { sceneToMermaid, type SceneElement } from "../src/lib/sceneMermaid";

function el(p: Partial<SceneElement> & Pick<SceneElement, "id" | "type">): SceneElement {
  return { frameId: null, containerId: null, boundElements: null, isDeleted: false, ...p };
}

// A shape with its label as a bound text child, as Excalidraw stores it.
function shape(id: string, type: string, label: string, extra: Partial<SceneElement> = {}): SceneElement[] {
  const textId = `${id}-text`;
  return [
    el({ id, type, boundElements: [{ id: textId, type: "text" }], ...extra }),
    el({ id: textId, type: "text", text: label, containerId: id }),
  ];
}

// An arrow from one shape to another, optionally with a bound label.
function arrow(id: string, from: string, to: string, label?: string): SceneElement[] {
  const out = [
    el({
      id,
      type: "arrow",
      startBinding: { elementId: from },
      endBinding: { elementId: to },
      boundElements: label ? [{ id: `${id}-text`, type: "text" }] : null,
    }),
  ];
  if (label) out.push(el({ id: `${id}-text`, type: "text", text: label, containerId: id }));
  return out;
}

test("rectangles, ellipses and diamonds become quoted nodes", () => {
  const scene = [
    ...shape("r1", "rectangle", "API"),
    ...shape("e1", "ellipse", "Cache"),
    ...shape("d1", "diamond", "Ready?"),
  ];
  const { source, dropped } = sceneToMermaid(scene);
  expect(source).toBe(
    ["flowchart LR", '  api["API"]', '  cache(["Cache"])', '  ready{"Ready?"}', ""].join("\n"),
  );
  expect(dropped).toBe(0);
});

test("an arrow between labeled shapes is an edge, its bound text the label", () => {
  const scene = [
    ...shape("a", "rectangle", "API"),
    ...shape("b", "rectangle", "Store"),
    ...arrow("ar", "a", "b", "writes"),
    ...arrow("ar2", "b", "a"),
  ];
  const { source, dropped } = sceneToMermaid(scene);
  expect(source).toBe(
    ["flowchart LR", '  api["API"]', '  store["Store"]', '  api -->|"writes"| store', "  store --> api", ""].join("\n"),
  );
  expect(dropped).toBe(0);
});

test("elements in a frame become a subgraph titled by the frame", () => {
  const frame = el({ id: "f", type: "frame", name: "Backend" });
  const scene = [
    frame,
    ...shape("a", "rectangle", "API", { frameId: "f" }),
    ...shape("c", "rectangle", "Client"),
    ...arrow("ar", "c", "a"),
  ];
  const { source, dropped } = sceneToMermaid(scene);
  expect(source).toBe(
    [
      "flowchart LR",
      '  client["Client"]',
      '  subgraph backend["Backend"]',
      '    api["API"]',
      "  end",
      "  client --> api",
      "",
    ].join("\n"),
  );
  expect(dropped).toBe(0);
});

test("a freedraw stroke is dropped and counted", () => {
  const scene = [...shape("a", "rectangle", "API"), el({ id: "s", type: "freedraw" })];
  const { source, dropped } = sceneToMermaid(scene);
  expect(source).toBe(["flowchart LR", '  api["API"]', ""].join("\n"));
  expect(dropped).toBe(1);
});

test("deleted elements are ignored, not counted", () => {
  const scene = [...shape("a", "rectangle", "API"), el({ id: "gone", type: "freedraw", isDeleted: true })];
  expect(sceneToMermaid(scene).dropped).toBe(0);
});

test("an unlabeled shape and an arrow to it are dropped", () => {
  const scene = [
    ...shape("a", "rectangle", "API"),
    el({ id: "blank", type: "rectangle" }),
    el({ id: "x", type: "arrow", startBinding: { elementId: "a" }, endBinding: { elementId: "blank" } }),
  ];
  const { source, dropped } = sceneToMermaid(scene);
  expect(source).toBe(["flowchart LR", '  api["API"]', ""].join("\n"));
  expect(dropped).toBe(2);
});

test("node ids are slugified from labels and deduplicated", () => {
  const scene = [...shape("a", "rectangle", "API"), ...shape("b", "rectangle", "api"), ...shape("c", "rectangle", "End")];
  const { source } = sceneToMermaid(scene);
  expect(source).toBe(
    ["flowchart LR", '  api["API"]', '  api_2["api"]', '  end_node["End"]', ""].join("\n"),
  );
});

test("labels that would break mermaid are escaped", () => {
  const scene = [...shape("a", "rectangle", 'Say "hi" #1'), ...shape("b", "rectangle", "Next")];
  const { source } = sceneToMermaid(scene);
  expect(source).toContain('say_hi_1["Say #quot;hi#quot; #35;1"]');
});
