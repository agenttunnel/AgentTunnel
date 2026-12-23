// The review view's own behavior: AutoPilot notes are readable in the rail,
// selected findings publish together in one call, and Copy findings is offered.
// Run with: NODE_ENV=test bun test tests
import { afterAll, beforeAll, expect, test } from "bun:test";
import { JSDOM } from "jsdom";
import type { ThreadState, ThreadSummary } from "../src/lib/appTypes";
import type { Rpc } from "../src/lib/rpc";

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

function fakeRpc(
  handle: (method: string, params: Record<string, any>) => unknown,
) {
  const calls: Call[] = [];
  const rpc = {
    call: async (method: string, params: Record<string, any>) => {
      calls.push({ method, params });
      return handle(method, params);
    },
    onNotification: () => () => undefined,
    onReconnect: () => () => undefined,
  } as unknown as Rpc;
  return { rpc, calls };
}

const PR = "https://github.com/o/r/pull/7";
const FINDINGS = [
  { severity: "high", file: "a.go", line: 3, title: "Nil guard", detail: "p can be nil" },
  { severity: "low", file: "b.go", line: 5, title: "Missing test", detail: "" },
];
const fence = "```findings\n" + JSON.stringify(FINDINGS) + "\n```";

const THREAD = {
  id: "t1",
  title: "Review #7: cache",
  autoMode: false,
  peerMailbox: false,
  reviewUrl: PR,
  messages: [
    { id: "m1", author: "solo", text: "## Summary\nIt caches the lookup.\n\n" + fence, at: "2026-12-22T10:00:00Z" },
    {
      id: "m2",
      author: "autopilot",
      text: "Autopilot picked opencode/small (90% sure) for this review.",
      at: "2026-12-22T10:01:00Z",
    },
  ],
} as unknown as ThreadState;

const SUMMARY = {
  id: "t1",
  title: "Review #7: cache",
  worktree: { path: "/tmp/review-7", branch: "pr-7", base: "main" },
} as unknown as ThreadSummary;

async function settle() {
  for (let i = 0; i < 12; i++) await Promise.resolve();
}

function buttonContaining(host: HTMLElement, text: string): HTMLButtonElement {
  const btn = [...host.querySelectorAll("button")].find((b) => b.textContent?.includes(text));
  if (!btn) throw new Error(`no button containing ${JSON.stringify(text)}: ${host.textContent}`);
  return btn as HTMLButtonElement;
}

async function mountWorkspace(rpc: Rpc, onError: (message: string) => void = () => undefined) {
  const react = await import("react");
  const { createRoot } = await import("react-dom/client");
  const { ReviewWorkspace } = await import("../src/components/ReviewWorkspace");
  target.IS_REACT_ACT_ENVIRONMENT = true;
  const host = document.createElement("div");
  document.body.appendChild(host);
  const root = createRoot(host);
  const act = react.act;
  await act(async () => {
    root.render(
      react.createElement(ReviewWorkspace, {
        rpc,
        thread: THREAD,
        summary: SUMMARY,
        threads: [],
        working: false,
        onSend: () => undefined,
        onOpenThread: () => undefined,
        onThreadsChanged: () => undefined,
        onError,
      }),
    );
    await settle();
  });
  const click = async (btn: HTMLButtonElement) => {
    await act(async () => {
      btn.dispatchEvent(new win.MouseEvent("click", { bubbles: true }));
      await settle();
    });
  };
  const close = async () => {
    await act(async () => {
      root.unmount();
    });
    host.remove();
  };
  return { host, click, act, close };
}

const branchReply = { branch: "pr-7", base: "main", url: PR, clipped: false, diff: { files: [] } };

test("review view shows AutoPilot logs, publishes selected findings together, and offers copy", async () => {
  const errors: string[] = [];
  const { rpc, calls } = fakeRpc((method, params) => {
    if (method === "review.watch") return { threadId: "t1" };
    if (method === "review.branch") return branchReply;
    if (method === "review.publishMany") {
      return {
        results: params.findings.map((f: any, i: number) => ({
          key: f.key,
          url: `${PR}#issuecomment-${i + 1}`,
        })),
      };
    }
    throw new Error(`unexpected RPC ${method}`);
  });
  const view = await mountWorkspace(rpc, (m) => errors.push(m));
  expect(view.host.textContent).toContain("Nil guard");
  expect(view.host.textContent).toContain("Copy findings");

  // The AutoPilot rail tab holds the decision notes.
  const autoTab = [...view.host.querySelectorAll('[role="tab"]')].find((b) => b.textContent?.includes("AutoPilot"));
  expect(autoTab).toBeTruthy();
  await view.click(autoTab as HTMLButtonElement);
  expect(view.host.textContent).toContain("Autopilot picked opencode/small");

  // Back to findings: select both and publish them in one RPC.
  const findingsTab = [...view.host.querySelectorAll('[role="tab"]')].find((b) => b.textContent?.includes("Findings"));
  await view.click(findingsTab as HTMLButtonElement);
  await view.click(buttonContaining(view.host, "Select all"));
  expect(view.host.textContent).toContain("2 selected");
  await view.click(buttonContaining(view.host, "Publish 2"));

  const batch = calls.filter((c) => c.method === "review.publishMany");
  expect(batch.length).toBe(1);
  expect(batch[0].params.threadId).toBe("t1");
  expect(batch[0].params.findings.map((f: any) => f.key).sort()).toEqual([
    "a.go:3:nil guard",
    "b.go:5:missing test",
  ]);
  for (const f of batch[0].params.findings) {
    expect(f.pr).toBe(7);
    expect(typeof f.title).toBe("string");
    expect(typeof f.severity).toBe("string");
  }
  expect(errors).toEqual([]);
  expect(view.host.textContent).toContain("Published ↗");

  // Copy findings writes the formatted list to the clipboard.
  const nav = navigator as any;
  const prior = Object.getOwnPropertyDescriptor(nav, "clipboard");
  let copied = "";
  Object.defineProperty(nav, "clipboard", {
    configurable: true,
    value: { writeText: async (text: string) => void (copied = text) },
  });
  try {
    await view.click(buttonContaining(view.host, "Copy findings"));
    expect(copied).toContain("## Review findings — Review #7: cache");
    expect(copied).toContain("- **[high]** Nil guard — `a.go:3`");
    expect(copied).toContain("- **[low]** Missing test — `b.go:5`");
    expect(view.host.textContent).toContain("Copied");
  } finally {
    if (prior) Object.defineProperty(nav, "clipboard", prior);
    else delete nav.clipboard;
  }
  await view.close();
});

test("a failed finding in a batch reports inline and keeps the rest published", async () => {
  const errors: string[] = [];
  const { rpc } = fakeRpc((method, params) => {
    if (method === "review.watch") return { threadId: "t1" };
    if (method === "review.branch") return branchReply;
    if (method === "review.publishMany") {
      return {
        results: params.findings.map((f: any, i: number) =>
          i === 1
            ? { key: f.key, error: "gh api: HTTP 500" }
            : { key: f.key, url: `${PR}#issuecomment-1` },
        ),
      };
    }
    throw new Error(`unexpected RPC ${method}`);
  });
  const view = await mountWorkspace(rpc, (m) => errors.push(m));
  await view.click(buttonContaining(view.host, "Select all"));
  await view.click(buttonContaining(view.host, "Publish 2"));
  expect(view.host.textContent).toContain("gh api: HTTP 500");
  expect(view.host.textContent).toContain("Published 1 of 2 findings");
  expect(view.host.textContent).toContain("Published ↗");
  expect(errors[0]).toContain("Published 1 of 2 findings");
  await view.close();
});
