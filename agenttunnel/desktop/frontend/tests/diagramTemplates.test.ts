// Every diagram template the design board can insert must convert to a scene.
// The converter measures the SVG mermaid renders, and jsdom has no layout, so
// the test installs a fixed-size measuring stub. It proves the templates parse
// and convert; it does not check geometry, which needs a real browser. In jsdom
// the ER, state and class parsers cannot find their nodes and fall back to a
// plain SVG image, so for those kinds the test checks only that a scene comes back.
// Run with: npm test
import { afterAll, beforeAll, expect, test } from "bun:test";
import { JSDOM } from "jsdom";
import { DIAGRAM_KINDS } from "../src/lib/diagrams";

type Converter = typeof import("@excalidraw/mermaid-to-excalidraw").parseMermaidToExcalidraw;

const target = globalThis as Record<string, unknown>;
// Globals this file adds, with the descriptor each one replaced (or undefined).
const replaced = new Map<string, PropertyDescriptor | undefined>();
let parse: Converter;

beforeAll(async () => {
  const win = new JSDOM("<!doctype html><html><body></body></html>", { url: "http://localhost/" }).window as any;
  replaced.set("window", Object.getOwnPropertyDescriptor(target, "window"));
  replaced.set("document", Object.getOwnPropertyDescriptor(target, "document"));
  for (const key of Object.getOwnPropertyNames(win)) {
    if (key === "window" || key === "document") continue;
    if (key in target) continue;
    replaced.set(key, undefined);
    Object.defineProperty(target, key, { configurable: true, writable: true, value: win[key] });
  }
  target.window = win;
  target.document = win.document;

  // Mermaid rejects a measured box of zero size as "not in render tree".
  const box = () => ({ x: 0, y: 0, width: 100, height: 20, top: 0, left: 0, right: 100, bottom: 20, toJSON() {} });
  for (const name of ["Element", "SVGElement", "SVGGraphicsElement"]) {
    const proto = win[name]?.prototype;
    if (!proto) continue;
    proto.getBBox = box;
    proto.getBoundingClientRect = box;
    proto.getComputedTextLength = () => 100;
  }
  parse = (await import("@excalidraw/mermaid-to-excalidraw")).parseMermaidToExcalidraw;
});

afterAll(() => {
  for (const key of replaced.keys()) delete target[key];
  for (const [key, desc] of replaced) if (desc) Object.defineProperty(target, key, desc);
});

for (const kind of DIAGRAM_KINDS) {
  test(`the ${kind.label} template converts to a scene`, async () => {
    const { elements } = await parse(kind.template);
    expect(elements.length).toBeGreaterThan(0);
  });
}
