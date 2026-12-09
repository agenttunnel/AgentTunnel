// The launcher overlay's list and preview model.
// Run with: npm test (bun test tests, no extra dependencies).
import { expect, test } from "bun:test";
import {
  commandSections,
  lastReply,
  launcherCommands,
  overlayCounts,
  overlayItems,
  overlayProgress,
  overlaySections,
  preferredProject,
  projectSections,
  type LauncherActions,
  type OverlayThread,
} from "../src/lib/overlay";

const projects = [
  { id: "p1", name: "agenttunnel" },
  { id: "p2", name: "website" },
];
const t = (id: string, extra: Partial<OverlayThread> = {}): OverlayThread => ({
  id,
  title: id,
  projectId: "p1",
  messages: 2,
  ...extra,
});
const keys = (query: string, threads: OverlayThread[]) => overlayItems(overlaySections(query, projects, threads)).map((i) => i.key);

test("an empty query lists threads most urgent first, keeping newest-first among equals", () => {
  const threads = [
    t("idle-new"),
    t("running", { runningAgents: 1 }),
    t("idle-old"),
    t("done", { unseen: true }),
    t("asking", { pendingQuestions: 1, runningAgents: 1 }),
  ];
  expect(keys("", threads)).toEqual([
    "thread:asking",
    "thread:done",
    "thread:running",
    "thread:idle-new",
    "thread:idle-old",
  ]);
});

test("archived threads never show", () => {
  expect(keys("", [t("a", { archived: true }), t("b")])).toEqual(["thread:b"]);
});

test("a query leads with one start row, then the orchestrator, then the matching threads", () => {
  const threads = [t("fix login", { projectId: "p2" }), t("add overlay")];
  const sections = overlaySections("overlay", projects, threads);
  expect(sections.map((s) => s.title)).toEqual(["Start a thread", "Orchestrator", "Threads"]);
  expect(overlayItems(sections).map((i) => i.key)).toEqual(["new", "master", "thread:add overlay"]);
  const first = overlayItems(sections)[0];
  expect(first.kind === "new" && first.prompt).toBe("overlay");
});

test("the project picker lists projects with the preferred one first, narrowed by the typed filter", () => {
  const threads = [t("fix login", { projectId: "p2" })];
  expect(overlayItems(projectSections("", "ship it", projects, threads)).map((i) => i.key)).toEqual([
    "project:p2",
    "project:p1",
  ]);
  const narrowed = overlayItems(projectSections("SITE", "ship it", projects, threads));
  expect(narrowed.map((i) => i.key)).toEqual(["project:p2"]);
  expect(narrowed[0]).toMatchObject({ kind: "project", prompt: "ship it" });
  expect(projectSections("nope", "ship it", projects, threads)).toEqual([]);
});

test("the preferred project is the newest live thread's, else the first project", () => {
  expect(preferredProject([t("x", { projectId: "p2", archived: true }), t("y")], projects)?.id).toBe("p1");
  expect(preferredProject([], projects)?.id).toBe("p1");
  expect(preferredProject([t("x", { projectId: "gone" })], [])).toBeUndefined();
});

test("the list is capped across sections", () => {
  const threads = Array.from({ length: 10 }, (_, i) => t(`t${i}`));
  expect(overlayItems(overlaySections("", projects, threads, 3))).toHaveLength(3);
  // A query's start rows count against the same budget.
  expect(overlayItems(overlaySections("t", projects, threads, 3))).toHaveLength(3);
});

test("the last reply is the newest lead message", () => {
  const messages = [
    { author: "user", text: "do it" },
    { author: "orchestrator", text: "first" },
    { author: "solo", text: "second" },
    { author: "user", text: "and more" },
  ];
  expect(lastReply(messages)).toBe("second");
  expect(lastReply(null)).toBeUndefined();
});

test("progress prefers the loaded detail and falls back to the list row", () => {
  const row = t("x", { runningAgents: 2, agents: 5 });
  expect(overlayProgress(row, null)).toMatchObject({ agentsRunning: 2, agentsTotal: 5 });
  const detail = {
    tasks: [{ status: "done" }, { status: "doing" }],
    agents: {
      a: { status: "running" },
      b: { status: "succeeded" },
      c: { status: "failed" },
    },
  };
  expect(overlayProgress(row, detail)).toEqual({
    tasksDone: 1,
    tasksTotal: 2,
    agentsRunning: 1,
    agentsDone: 1,
    agentsFailed: 1,
    agentsTotal: 3,
  });
});

test("counts separate what needs the user from what is merely working", () => {
  const threads = [
    t("a", { pendingQuestions: 1 }),
    t("b", { runningAgents: 1 }),
    t("c", { unseen: true }),
    t("d", { pendingQuestions: 2 }),
  ];
  const counts = overlayCounts(
    overlayItems(overlaySections("", projects, threads)).flatMap((i) => (i.kind === "thread" ? [i] : [])),
  );
  expect(counts).toEqual({ asking: 2, running: 1, unseen: 1 });
});

test("a query offers the master orchestrator between new threads and matches", () => {
  const sections = overlaySections("fix the build", projects, [t("fix the build")]);
  expect(sections.map((s) => s.key)).toEqual(["start", "master", "matches"]);
  expect(sections[1].items[0]).toMatchObject({ kind: "master", prompt: "fix the build" });
});

const noop = () => undefined;
const actions = (calls: string[]): LauncherActions => ({
  forward: (name, arg) => calls.push(`forward ${name} ${arg}`.trim()),
  stop: () => calls.push("stop"),
  toggleAuto: noop,
  togglePeers: noop,
  btw: (q) => calls.push(`btw ${q}`),
  newThread: (p) => calls.push(`new ${p}`),
  start: (mode, prompt) => calls.push(`start ${mode} ${prompt}`.trim()),
  rename: (title) => calls.push(`rename ${title}`),
  archive: noop,
  remove: noop,
  master: (text) => calls.push(`master ${text}`),
});

test("the launcher offers every composer command, forwarding window ones to the app", () => {
  const calls: string[] = [];
  const cmds = launcherCommands(() => actions(calls), true);
  const names = cmds.map((c) => c.name);
  for (const name of ["review", "files", "agents", "split", "settings", "stop", "btw", "master", "rename", "delete"]) {
    expect(names).toContain(name);
  }
  cmds.find((c) => c.name === "review")!.run("");
  cmds.find((c) => c.name === "split")!.run("down");
  cmds.find((c) => c.name === "stop")!.run("");
  cmds.find((c) => c.name === "new")!.run("ship it");
  expect(calls).toEqual(["forward review", "forward split down", "stop", "new ship it"]);
});

test("/start takes a mode as its first word and the rest as the prompt", () => {
  const calls: string[] = [];
  const cmds = launcherCommands(() => actions(calls), true);
  const start = cmds.find((c) => c.name === "start")!;
  start.run("plan how do auth work");
  start.run("design draw the pipeline");
  start.run("review https://github.com/o/r/pull/9");
  start.run("fix the flaky test");
  // An unknown first word is the prompt, not a mode.
  start.run("");
  expect(calls).toEqual([
    "start plan how do auth work",
    "start design draw the pipeline",
    "start review https://github.com/o/r/pull/9",
    "start implement fix the flaky test",
    "start implement",
  ]);
});

test("the launcher offers /start even without a desktop window to forward to", () => {
  // Starting a thread is a daemon call, not a window command.
  expect(launcherCommands(() => actions([]), false).map((c) => c.name)).toContain("start");
});

test("without a desktop window the launcher drops the commands it cannot forward", () => {
  const names = launcherCommands(() => actions([]), false).map((c) => c.name);
  expect(names).not.toContain("review");
  expect(names).toContain("stop");
  expect(names).toContain("master");
});

test("a slash query lists matching commands, and a typed argument narrows to one", () => {
  const cmds = launcherCommands(() => actions([]), true);
  const listed = overlayItems(commandSections("/re", cmds, "my thread"));
  expect(listed[0]).toMatchObject({ kind: "command", arg: "" });
  expect(listed.map((i) => (i.kind === "command" ? i.command.name : ""))).toContain("rename");
  expect(commandSections("/re", cmds, "my thread")[0].title).toBe("Commands · my thread");
  const one = overlayItems(commandSections("/rename New title", cmds));
  expect(one).toHaveLength(1);
  expect(one[0]).toMatchObject({ kind: "command", arg: "New title" });
  expect(commandSections("/nope x", cmds)).toEqual([]);
});
