// Component tests for the artifact list and viewer: switching scopes must drop
// the old open viewer and read the new ledger, and workflow.changed follows a
// run and a thread whose ledger names it. Run with: NODE_ENV=test bun test tests
import { afterAll, beforeAll, expect, test } from "bun:test";
import { JSDOM } from "jsdom";
import type { Rpc } from "../src/lib/rpc";
import { RELOAD_DEBOUNCE_MS } from "../src/lib/workflowChanges";

const target = globalThis as Record<string, unknown>;
const replaced = new Map<string, PropertyDescriptor | undefined>();
let win: any;

beforeAll(() => {
  win = new JSDOM("<!doctype html><html><body></body></html>", { url: "http://localhost/" }).window as any;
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

type Call = { method: string; params: Record<string, any> };
type NotificationHandler = (n: { method: string; params: unknown }) => void;

function fakeRpc(handle: (method: string, params: Record<string, any>) => unknown) {
  const calls: Call[] = [];
  const handlers = new Set<NotificationHandler>();
  const rpc = {
    call: async (method: string, params: Record<string, any>) => {
      calls.push({ method, params });
      return handle(method, params);
    },
    onNotification: (fn: NotificationHandler) => {
      handlers.add(fn);
      return () => {
        handlers.delete(fn);
      };
    },
  } as unknown as Rpc;
  return {
    rpc,
    calls,
    notify(method: string, params: unknown) {
      for (const h of [...handlers]) h({ method, params });
    },
  };
}

function artifact(id: string, title: string, ledger: string, seq: number) {
  return {
    id,
    ledger,
    seq,
    kind: "plan" as const,
    node: "plan",
    title,
    revision: 1,
    threadId: "t1",
    turn: 1,
    author: "agent" as const,
    bodyBytes: 10,
    createdAt: "2026-12-12T00:00:00Z",
    prevHash: "",
    hash: `hash-${id}`,
  };
}

function listing(ledger: string, artifacts: ReturnType<typeof artifact>[]) {
  return {
    ledger,
    artifacts,
    deliveries: [],
    verify: { ok: true, head: "h", records: artifacts.length },
  };
}

async function settle() {
  for (let i = 0; i < 12; i++) await Promise.resolve();
}

function buttonByText(host: HTMLElement, text: string): HTMLButtonElement {
  const btn = [...host.querySelectorAll("button")].find((b) => b.textContent === text);
  if (!btn) throw new Error(`no button with text ${JSON.stringify(text)}`);
  return btn as HTMLButtonElement;
}

async function mountArtifactList(rpc: Rpc, scope: { runId: string } | { threadId: string }) {
  const react = await import("react");
  const { createRoot } = await import("react-dom/client");
  const { ArtifactList } = await import("../src/components/ArtifactList");
  target.IS_REACT_ACT_ENVIRONMENT = true;
  const host = document.createElement("div");
  document.body.appendChild(host);
  const root = createRoot(host);
  const act = react.act;
  const render = async (next: { runId: string } | { threadId: string }) => {
    await act(async () => {
      root.render(react.createElement(ArtifactList, { rpc, scope: next }));
      await settle();
    });
  };
  await render(scope);
  const close = async () => {
    await act(async () => {
      root.unmount();
    });
    host.remove();
  };
  return { host, render, close, act };
}

test("a scope switch closes the old viewer and reads the new ledger", async () => {
  const oldPlan = artifact("a1", "Old plan", "ledger-1", 1);
  const newPlan = artifact("a2", "New plan", "ledger-2", 1);
  const { rpc, calls } = fakeRpc((method, params) => {
    if (method === "artifact.list") {
      if (params.runId === "r1") return listing("ledger-1", [oldPlan]);
      if (params.runId === "r2") return listing("ledger-2", [newPlan]);
    }
    if (method === "artifact.get") {
      if (params.ledger === "ledger-1" && params.id === "a1") return { ...oldPlan, body: "OLD BODY" };
      if (params.ledger === "ledger-2" && params.id === "a2") return { ...newPlan, body: "NEW BODY" };
    }
    throw new Error(`unexpected call ${method} ${JSON.stringify(params)}`);
  });

  const view = await mountArtifactList(rpc, { runId: "r1" });
  expect(view.host.textContent).toContain("Old plan");

  await view.act(async () => {
    buttonByText(view.host, "Old plan").dispatchEvent(new win.MouseEvent("click", { bubbles: true }));
    await settle();
  });
  expect(calls.some((c) => c.method === "artifact.get" && c.params.ledger === "ledger-1" && c.params.id === "a1")).toBe(true);
  expect(view.host.textContent).toContain("OLD BODY");

  // The same component instance now points at another run.
  await view.render({ runId: "r2" });
  expect(view.host.textContent).not.toContain("OLD BODY");
  expect(view.host.textContent).toContain("New plan");
  expect(calls.filter((c) => c.method === "artifact.get").length).toBe(1);

  await view.act(async () => {
    buttonByText(view.host, "New plan").dispatchEvent(new win.MouseEvent("click", { bubbles: true }));
    await settle();
  });
  expect(calls.some((c) => c.method === "artifact.get" && c.params.ledger === "ledger-2" && c.params.id === "a2")).toBe(true);
  expect(view.host.textContent).toContain("NEW BODY");
  await view.close();
});

// debounceTimers records the debounced reload callbacks instead of waiting on a
// wall-clock timer, so a test can flush them inline.
function debounceTimers() {
  const realSet = win.setTimeout;
  const realClear = win.clearTimeout;
  const pending = new Map<number, () => void>();
  let next = 1;
  win.setTimeout = (fn: () => void, delay?: number, ...args: unknown[]) => {
    if (delay !== RELOAD_DEBOUNCE_MS) return realSet(fn, delay, ...args);
    const id = next++;
    pending.set(id, fn);
    return id;
  };
  win.clearTimeout = (id: number) => {
    if (!pending.delete(id)) realClear(id);
  };
  return {
    count: () => pending.size,
    flush() {
      const due = [...pending.values()];
      pending.clear();
      for (const fn of due) fn();
    },
    restore() {
      win.setTimeout = realSet;
      win.clearTimeout = realClear;
    },
  };
}

test("workflow.changed refreshes a run scope and a thread whose ledger is that run", async () => {
  const runAudit = artifact("a1", "Run artifact", "r1", 1);
  const stageAudit = artifact("a2", "Stage artifact", "r1", 1);
  const pipeAudit = artifact("a3", "Pipeline artifact", "th_pipe", 1);
  const { rpc, calls, notify } = fakeRpc((method, params) => {
    if (method === "artifact.list") {
      if (params.runId === "r1") return listing("r1", [runAudit]);
      if (params.threadId === "th_stage") return listing("r1", [stageAudit]);
      if (params.threadId === "th_pipe") return listing("th_pipe", [pipeAudit]);
    }
    throw new Error(`unexpected call ${method} ${JSON.stringify(params)}`);
  });
  const listCalls = () => calls.filter((c) => c.method === "artifact.list").length;
  const timers = debounceTimers();
  try {
    const runView = await mountArtifactList(rpc, { runId: "r1" });
    expect(listCalls()).toBe(1);
    await runView.act(async () => {
      notify("workflow.changed", { runId: "r2" });
      expect(timers.count()).toBe(0);
      notify("workflow.changed", { runId: "r1" });
      expect(timers.count()).toBe(1);
      timers.flush();
      await settle();
    });
    expect(listCalls()).toBe(2);
    await runView.close();

    const stageView = await mountArtifactList(rpc, { threadId: "th_stage" });
    expect(listCalls()).toBe(3);
    await stageView.act(async () => {
      notify("workflow.changed", { runId: "r_other" });
      expect(timers.count()).toBe(0);
      notify("workflow.changed", { runId: "r1" });
      expect(timers.count()).toBe(1);
      timers.flush();
      await settle();
    });
    expect(listCalls()).toBe(4);
    await stageView.close();

    const pipeView = await mountArtifactList(rpc, { threadId: "th_pipe" });
    const before = listCalls();
    expect(before).toBe(5);
    await pipeView.act(async () => {
      notify("workflow.changed", { runId: "r1" });
      expect(timers.count()).toBe(0);
      timers.flush();
      await settle();
    });
    expect(listCalls()).toBe(before);
    await pipeView.close();
  } finally {
    timers.restore();
  }
});
