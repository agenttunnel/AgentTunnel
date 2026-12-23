// A pending question card's Escape must stay inside the card: the island's
// panel treats a raw Escape as cancel and collapses the row carrying the
// card — discarding the answer being typed — and the launcher closes the
// same way. The card claims the key, so no ancestor gets to act on it.
import { afterAll, beforeAll, expect, test } from "bun:test";
import { JSDOM } from "jsdom";

const target = globalThis as Record<string, unknown>;
// Globals this file adds, with the descriptor each one replaced (or undefined).
const replaced = new Map<string, PropertyDescriptor | undefined>();

beforeAll(() => {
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
});

afterAll(() => {
  for (const key of replaced.keys()) delete target[key];
  for (const [key, desc] of replaced) if (desc) Object.defineProperty(target, key, desc);
});

test("Escape inside a pending card never reaches the panel above it", async () => {
  const react = await import("react");
  const { createRoot } = await import("react-dom/client");
  const { QuestionCard } = await import("../src/components/QuestionCard");
  target.IS_REACT_ACT_ENVIRONMENT = true;

  const host = document.createElement("div");
  document.body.appendChild(host);
  const reached: string[] = [];
  const root = createRoot(host);
  await react.act(() => {
    root.render(
      react.createElement(
        "div",
        { onKeyDown: (e: { key: string }) => reached.push(e.key) },
        react.createElement(QuestionCard, {
          question: {
            questionId: "q1",
            agentId: "a1",
            kind: "text",
            question: "Which database?",
            status: "pending",
            at: "",
          },
          askedBy: "a1",
          onAnswer: async () => {},
          onDismiss: async () => {},
        }),
      ),
    );
  });
  const input = host.querySelector("textarea");
  if (!input) throw new Error("pending question card rendered no textarea");
  const key = (k: string) =>
    new (window as typeof globalThis & { KeyboardEvent: typeof KeyboardEvent }).KeyboardEvent("keydown", {
      key: k,
      bubbles: true,
      cancelable: true,
    });
  const esc = key("Escape");
  await react.act(() => {
    input.dispatchEvent(esc);
  });
  expect(reached).toEqual([]); // the panel above learned nothing
  expect(esc.defaultPrevented).toBe(true); // …and the card claimed the key
  await react.act(() => {
    input.dispatchEvent(key("z"));
  });
  expect(reached).toEqual(["z"]); // other keys still travel, so the check is honest
  await react.act(() => {
    root.unmount();
  });
  host.remove();
});
