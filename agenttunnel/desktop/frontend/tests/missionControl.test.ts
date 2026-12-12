// Mission Control's pure logic: the lead and turn of a running thread, the asker
// label, when a thread's details are read again, and the row store behind each
// running line. The store's live chunks wait for an animation frame, so this
// test installs a frame clock that runs only when the test calls it.
import { afterAll, beforeAll, expect, test } from "bun:test";
import type { ThreadState, ThreadSummary } from "../src/App";
import type { LiveLine, LogChunk } from "../src/lib/liveLog";

// The status line's module chain loads the desktop's preferences, which listen
// to window at load; the test runtime has none, so a stand-in is set just for
// the import and removed after, so no other test sees it. The stand-in carries
// no-op timers: files load concurrently, and the wails drag module polls
// window.setInterval when its import races this one.
const mcGlobals = globalThis as { window?: unknown };
const mcHadWindow = "window" in mcGlobals;
mcGlobals.window ??= {
  addEventListener() {},
  removeEventListener() {},
  setInterval: () => 0,
  clearInterval() {},
};
const {
  ROW_LINES,
  askerName,
  changesDetails,
  createReader,
  createRunStore,
  detailKey,
  keepOrder,
  runningTurn,
  threadsInPlaces,
  trimLines,
} = await import("../src/lib/missionControl");
if (!mcHadWindow) delete mcGlobals.window;

type Agent = NonNullable<ThreadState["agents"]>[string];
type Thread = Pick<ThreadState, "agents" | "agentOrder" | "messages">;

const agent = (id: string, over: Partial<Agent> = {}): Agent =>
  ({ id, role: "orchestrator", harness: "claude", model: "m", task: "", status: "running", ...over }) as Agent;

const thread = (agents: Agent[], messages: { author: string; at: string }[] = []): Thread => ({
  agents: Object.fromEntries(agents.map((a) => [a.id, a])),
  agentOrder: agents.map((a) => a.id),
  messages: messages.map((m, i) => ({ id: `m${i}`, text: "", ...m })),
});

const T1 = "2026-01-01T10:00:00Z";
const T2 = "2026-01-01T10:05:00Z";
const T3 = "2026-01-01T10:09:00Z";

test("a turn's leads are the running agents with no parent", () => {
  const t = thread(
    [agent("lead"), agent("helper", { parentAgentId: "lead" }), agent("done", { status: "succeeded" })],
    [{ author: "user", at: T1 }],
  );
  const turn = runningTurn(t);
  expect([...turn.leads]).toEqual(["lead"]);
  expect(turn.since).toBe(Date.parse(T1));
});

test("a turn opens at the newest user prompt", () => {
  const t = thread([agent("lead")], [
    { author: "user", at: T1 },
    { author: "orchestrator", at: T2 },
    { author: "user", at: T3 },
  ]);
  expect(runningTurn(t).since).toBe(Date.parse(T3));
});

test("a thread with no prompt opens at its first running agent's start", () => {
  const t = thread(
    [agent("finished", { status: "succeeded", startedAt: T1 }), agent("first", { startedAt: T2 }), agent("second", { startedAt: T3 })],
    [{ author: "orchestrator", at: T1 }],
  );
  expect(runningTurn(t).since).toBe(Date.parse(T2));
});

test("the asker is named by the agent, then its role, then the role id", () => {
  const agents = {
    named: agent("named", { name: "Ada", role: "reviewer" }),
    roled: agent("roled", { role: "reviewer" }),
    bare: agent("bare", { role: "custom-role" }),
  };
  const roles = { reviewer: "Reviewer" };
  expect(askerName(agents, roles, "named")).toBe("Ada");
  expect(askerName(agents, roles, "roled")).toBe("Reviewer");
  expect(askerName(agents, roles, "bare")).toBe("custom-role");
  expect(askerName(agents, roles, "gone")).toBe("Agent");
});

test("an idle thread's details are read again when its updatedAt moves", () => {
  const base = { id: "t", title: "x", updatedAt: T1, pendingQuestions: 0, runningAgents: 0 } as ThreadSummary;
  expect(detailKey({ ...base, title: "renamed" })).toBe(detailKey(base));
  expect(detailKey({ ...base, updatedAt: T2 })).not.toBe(detailKey(base));
  expect(detailKey({ ...base, pendingQuestions: 1 })).not.toBe(detailKey(base));
});

test("a running thread's details ignore updatedAt, which moves on every durable event", () => {
  const base = { id: "t", title: "x", updatedAt: T1, pendingQuestions: 0, runningAgents: 1 } as ThreadSummary;
  expect(detailKey({ ...base, updatedAt: T2 })).toBe(detailKey(base));
  expect(detailKey({ ...base, pendingQuestions: 1 })).not.toBe(detailKey(base));
  expect(detailKey({ ...base, runningAgents: 2 })).not.toBe(detailKey(base));
});

test("only lifecycle events re-read a thread's details; output and usage never do", () => {
  expect(changesDetails("agent.status-changed")).toBe(true);
  expect(changesDetails("thread.message-sent")).toBe(true);
  expect(changesDetails("thread.question-asked")).toBe(true);
  expect(changesDetails("agent.output")).toBe(false);
  expect(changesDetails("agent.usage-recorded")).toBe(false);
});

test("a row keeps its newest lines and the newest line of each agent before them", () => {
  const line = (agentId: string, i: number): LiveLine => ({ id: i, agentId, kind: "text", text: `${i}` });
  const lines = [line("lead", 0), ...Array.from({ length: ROW_LINES + 40 }, (_, i) => line("helper", i + 1))];
  const kept = trimLines(lines);
  // The lead's line, the newest helper line before the cut, then the newest ROW_LINES.
  expect(kept.length).toBe(ROW_LINES + 2);
  expect(kept[0].agentId).toBe("lead");
  expect(kept[1]).toEqual(line("helper", 40));
  expect(kept[kept.length - 1].id).toBe(ROW_LINES + 40);

  const short = Array.from({ length: 5 }, (_, i) => line("lead", i));
  expect(trimLines(short)).toBe(short);
});

test("only threads in General or a configured project are shown", () => {
  const places = new Set(["@general", "p1"]);
  const threads = [
    { id: "general", general: true },
    { id: "project", projectId: "p1" },
    { id: "removed", projectId: "gone" },
    { id: "placeless" },
  ];
  expect(threadsInPlaces(threads, places).map((t) => t.id)).toEqual(["general", "project"]);
});

test("a group keeps the order it was shown in; new threads append in the order given", () => {
  expect(keepOrder(["c", "a"], [{ id: "a" }, { id: "b" }, { id: "c" }]).map((t) => t.id)).toEqual(["c", "a", "b"]);
  expect(keepOrder(["c", "gone", "a"], [{ id: "a" }, { id: "d" }, { id: "c" }]).map((t) => t.id)).toEqual(["c", "a", "d"]);
});

// A frame clock that runs only when the test asks, scoped to this file.
const frames: FrameRequestCallback[] = [];
const g = globalThis as { requestAnimationFrame?: unknown; cancelAnimationFrame?: unknown };
let savedRaf: unknown;
let savedCaf: unknown;
beforeAll(() => {
  savedRaf = g.requestAnimationFrame;
  savedCaf = g.cancelAnimationFrame;
  g.requestAnimationFrame = (cb: FrameRequestCallback) => frames.push(cb);
  g.cancelAnimationFrame = () => undefined;
});
afterAll(() => {
  g.requestAnimationFrame = savedRaf;
  g.cancelAnimationFrame = savedCaf;
});
function runFrames() {
  for (const cb of frames.splice(0)) cb(0);
}

const chunk = (agentId: string, kind: string, text: string, at = T2): LogChunk => ({ agentId, kind, text, at });

test("a row's status follows its lead, and notifies only when the label changes", () => {
  const store = createRunStore();
  store.setTurn("t", { leads: new Set(["lead"]), since: Date.parse(T1) });
  let notified = 0;
  store.subscribe("t", () => notified++);

  const token = store.open("t");
  expect(store.status("t").kind).toBe("starting");
  // Live output before the snapshot lands waits for it, then merges with it.
  store.frame("t", chunk("lead", "text", "Looking into it"));
  expect(frames.length).toBe(0);
  store.snapshot("t", token, [chunk("helper", "reasoning", "old helper", T1)]);
  expect(store.status("t")).toEqual({ kind: "writing", detail: "" });
  expect(notified).toBe(1);

  // More of the same reply, and a helper's chatter, leave the label alone.
  store.frame("t", chunk("lead", "text", " more"));
  store.frame("t", chunk("helper", "text", "helper chatter"));
  runFrames();
  expect(store.status("t").kind).toBe("writing");
  expect(notified).toBe(1);

  // A lead's command changes the label and carries its detail.
  store.frame("t", {
    agentId: "lead",
    kind: "tool",
    text: "",
    at: T3,
    tool: { id: "c1", name: "shell", command: "bun test", status: "running" },
  });
  runFrames();
  expect(store.status("t")).toEqual({ kind: "command", detail: "bun test" });
  expect(notified).toBe(2);
});

test("chunks from an earlier run of a row are dropped", () => {
  const store = createRunStore();
  store.setTurn("t", { leads: new Set(["lead"]), since: Date.parse(T1) });
  const old = store.open("t");
  store.snapshot("t", old, []);
  // Queued for the frame, then the row is closed and reopened before it runs.
  store.frame("t", chunk("lead", "text", "queued", T2));
  store.close("t");
  const fresh = store.open("t");
  store.snapshot("t", fresh, []);
  runFrames();
  expect(store.status("t").kind).toBe("starting");

  // A snapshot from the earlier run is ignored; the fresh one is kept.
  store.snapshot("t", old, [chunk("lead", "text", "stale snapshot", T2)]);
  expect(store.status("t").kind).toBe("starting");
  store.frame("t", chunk("lead", "text", "fresh", T2));
  runFrames();
  expect(store.status("t").kind).toBe("writing");
});

test("a thread without an open row drops its output, and retain closes rows nothing shows", () => {
  const store = createRunStore();
  store.frame("nobody", chunk("lead", "text", "lost"));
  runFrames();
  expect(store.isOpen("nobody")).toBe(false);

  store.open("a");
  store.open("b");
  store.retain(new Set(["a"]));
  expect(store.isOpen("a")).toBe(true);
  expect(store.isOpen("b")).toBe(false);
});

test("a row's status is right when the log arrives before the turn is known", () => {
  const store = createRunStore();
  const token = store.open("t");
  // The lead's line is older than 120 helper lines, and the turn is not known yet.
  const helpers = Array.from({ length: ROW_LINES + 80 }, (_, i) => chunk("helper", "text", `h${i}`, T2));
  store.snapshot("t", token, [chunk("lead", "text", "Checking the build", T1), ...helpers]);
  expect(store.status("t").kind).toBe("starting");
  store.setTurn("t", { leads: new Set(["lead"]), since: Date.parse(T1) });
  expect(store.status("t")).toEqual({ kind: "writing", detail: "" });
});

// A read that is still in flight: its reply is released by the test.
function deferredReads() {
  const calls: string[] = [];
  const replies: (() => void)[] = [];
  const read = (key: string) =>
    new Promise<void>((resolve) => {
      calls.push(key);
      replies.push(resolve);
    });
  return { calls, replies, read };
}
// Lets the reader's bookkeeping run after a reply resolves.
const settle = () => Promise.resolve().then(() => Promise.resolve());

test("a slow read is applied, and requests during it run one trailing read", async () => {
  const { calls, replies, read } = deferredReads();
  const run = createReader(read);
  run("t");
  run("t");
  run("t");
  expect(calls).toEqual(["t"]);
  replies.shift()?.();
  await settle();
  expect(calls).toEqual(["t", "t"]);
  replies.shift()?.();
  await settle();
  expect(calls).toEqual(["t", "t"]);
});

test("a failed read releases its key, so the next request reads again", async () => {
  const calls: string[] = [];
  const run = createReader(async (key) => {
    calls.push(key);
    throw new Error("daemon down");
  });
  run("t");
  await settle();
  run("t");
  await settle();
  expect(calls).toEqual(["t", "t"]);
});
