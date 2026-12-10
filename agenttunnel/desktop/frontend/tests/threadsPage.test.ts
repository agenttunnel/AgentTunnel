// The all-threads page lists running threads apart from the rest.
import { expect, test } from "bun:test";
import type { ThreadSummary } from "../src/App";
import { splitRunning } from "../src/components/ThreadsPage";

const thread = (id: string, extra: Partial<ThreadSummary> = {}): ThreadSummary => ({
  id,
  title: id,
  messages: 1,
  agents: 1,
  autoMode: false,
  projectId: "p1",
  updatedAt: "2026-12-09T12:00:00Z",
  ...extra,
});

test("threads with live agents are split from the rest", () => {
  const out = splitRunning([
    thread("idle"),
    thread("busy", { runningAgents: 2 }),
    thread("asking", { pendingQuestions: 1 }),
  ]);
  expect(out.running.map((t) => t.id)).toEqual(["busy"]);
  expect(out.rest.map((t) => t.id)).toEqual(["idle", "asking"]);
});

test("archived threads stay out of both lists", () => {
  const out = splitRunning([thread("gone", { archived: true, runningAgents: 1 }), thread("kept")]);
  expect(out.running).toEqual([]);
  expect(out.rest.map((t) => t.id)).toEqual(["kept"]);
});

test("each side sorts newest first", () => {
  const out = splitRunning([
    thread("old", { updatedAt: "2026-12-01T00:00:00Z" }),
    thread("new", { updatedAt: "2026-12-08T00:00:00Z" }),
    thread("live-old", { runningAgents: 1, updatedAt: "2026-12-02T00:00:00Z" }),
    thread("live-new", { runningAgents: 1, updatedAt: "2026-12-07T00:00:00Z" }),
  ]);
  expect(out.rest.map((t) => t.id)).toEqual(["new", "old"]);
  expect(out.running.map((t) => t.id)).toEqual(["live-new", "live-old"]);
});

test("a search keeps the ranking it was given", () => {
  const ranked = [thread("second", { updatedAt: "2026-12-01T00:00:00Z" }), thread("first", { updatedAt: "2026-12-08T00:00:00Z" })];
  expect(splitRunning(ranked, true).rest.map((t) => t.id)).toEqual(["second", "first"]);
});

// The page's three steps, driven in jsdom: tips, then the project, then the composer.
import { JSDOM } from "jsdom";

// One DOM for the file, installed before React loads: React reads the document
// once at import to learn which events it can rely on.
const dom = new JSDOM("<!doctype html><body></body>", { pretendToBeVisual: true });
Object.assign(globalThis, { window: dom.window, document: dom.window.document, IS_REACT_ACT_ENVIRONMENT: true });
const { createElement, act } = await import("react");
const { createRoot } = await import("react-dom/client");
const { ThreadsPage } = await import("../src/components/ThreadsPage");

async function mount(props: { projects: { id: string; name: string; path: string; threads: number }[]; startNew?: boolean }) {
  const started: [string, string][] = [];
  const container = dom.window.document.createElement("div");
  dom.window.document.body.appendChild(container);
  const root = createRoot(container);
  await act(async () => {
    root.render(
      createElement(ThreadsPage, {
        threads: [],
        onOpen: () => undefined,
        onStart: (pid: string, prompt: string) => void started.push([pid, prompt]),
        ...props,
      }),
    );
  });
  const key = (init: KeyboardEventInit) =>
    act(async () => void dom.window.dispatchEvent(new dom.window.KeyboardEvent("keydown", { bubbles: true, cancelable: true, ...init })));
  const text = () => container.textContent ?? "";
  const q = (sel: string) => container.querySelector(sel);
  return { dom, container, started, key, text, q, root };
}

const P = (id: string) => ({ id, name: `proj-${id}`, path: `/src/${id}`, threads: 0 });

test("the page opens on tips, Mod+N asks for the project, a pick shows the composer, Enter starts", async () => {
  const t = await mount({ projects: [P("a"), P("b")] });
  expect(t.text()).toContain("to create a new thread");
  expect(t.q("textarea")).toBeNull();

  await t.key({ key: "n", ctrlKey: true });
  expect(t.text()).toContain("Which project?");
  expect(t.q("textarea")).toBeNull();

  const items = [...t.container.querySelectorAll<HTMLButtonElement>(".threads-pick-item")];
  expect(items.map((b) => b.textContent)).toEqual(["proj-a/src/a", "proj-b/src/b"]);
  await act(async () => void items[1].click());
  const ta = t.q("textarea") as HTMLTextAreaElement;
  expect(ta).not.toBeNull();
  expect(t.text()).toContain("proj-b");

  const set = Object.getOwnPropertyDescriptor(t.dom.window.HTMLTextAreaElement.prototype, "value")!.set!;
  await act(async () => {
    set.call(ta, "fix the bug");
    ta.dispatchEvent(new t.dom.window.Event("input", { bubbles: true }));
  });
  await act(async () => void ta.dispatchEvent(new t.dom.window.KeyboardEvent("keydown", { key: "Enter", bubbles: true, cancelable: true })));
  expect(t.started).toEqual([["b", "fix the bug"]]);
  await act(async () => void t.root.unmount());
});

test("Esc on the project step goes back to the tips", async () => {
  const t = await mount({ projects: [P("a"), P("b")], startNew: true });
  expect(t.text()).toContain("Which project?");
  await t.key({ key: "Escape" });
  expect(t.text()).toContain("to create a new thread");
  await act(async () => void t.root.unmount());
});

test("a single project skips the project step", async () => {
  const t = await mount({ projects: [P("a")] });
  await t.key({ key: "n", metaKey: true });
  expect(t.q("textarea")).not.toBeNull();
  expect(t.text()).not.toContain("Which project?");
  await act(async () => void t.root.unmount());
});

test("with no project the step says to open one and offers no composer", async () => {
  const t = await mount({ projects: [], startNew: true });
  expect(t.text()).toContain("Open a project first");
  expect(t.q("textarea")).toBeNull();
  await act(async () => void t.root.unmount());
});
