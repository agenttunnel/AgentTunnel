// Tool-call steps: grouping by kind, the kind of each harness's tool, one-line
// summaries, failed and stopped counts, and determinism.
// Run with: npm test (bun test tests, no extra dependencies).
import { expect, test } from "bun:test";
import type { ToolCall } from "../src/lib/toolCalls";
import { groupToolSteps, stableRowKeys, summarizeStep, toolStepKind, type StepLine } from "../src/lib/toolSteps";

type Line = StepLine & { text: string };

let seq = 0;
/** A finished call, as the folded log holds it. */
function call(name: string, over: Partial<ToolCall> = {}, agentId = "a1"): Line {
  const id = `t${++seq}`;
  return { kind: "tool", agentId, text: name, tool: { id, name, status: "done", ...over } };
}
const text = (t: string, agentId = "a1"): Line => ({ kind: "text", agentId, text: t });

/** The summary text of a group of calls, through the same path the UI takes. */
function summaryOf(lines: Line[], stopped = false) {
  const rows = groupToolSteps(lines);
  const step = rows.find((r) => r.type === "step");
  if (!step || step.type !== "step") throw new Error("no step");
  return summarizeStep(step.kind, step.lines, stopped);
}

test("two or more consecutive calls of one kind form a step; a lone call stays a line", () => {
  const a = call("Read", { path: "internal/x/a.go" });
  const b = call("Read", { path: "internal/x/b.go" });
  const c = call("Bash", { command: "ls" });
  const rows = groupToolSteps([a, b, c]);
  expect(rows.map((r) => r.type)).toEqual(["step", "line"]);
  expect(rows[0]).toMatchObject({ type: "step", index: 0, kind: "read" });
  expect(rows[1]).toMatchObject({ type: "line", index: 2, line: c });
});

test("a non-tool line ends a run, and a result-only line breaks it too", () => {
  const rows = groupToolSteps([
    call("Read", { path: "a.go" }),
    text("thinking out loud"),
    call("Read", { path: "b.go" }),
    call("Read", { path: "c.go" }),
    { kind: "raw", agentId: "a1", text: "orphaned output", tool: { id: "gone", status: "done" } },
    call("Read", { path: "d.go" }),
  ]);
  expect(rows.map((r) => [r.type, r.index])).toEqual([
    ["line", 0],
    ["line", 1],
    ["step", 2],
    ["line", 4],
    ["line", 5],
  ]);
});

test("a run never spans two agents", () => {
  const rows = groupToolSteps([call("Read", { path: "a.go" }, "a1"), call("Read", { path: "b.go" }, "a2")]);
  expect(rows.map((r) => r.type)).toEqual(["line", "line"]);
});

test("harness tool names map to step kinds", () => {
  const kind = (name: string, over: Partial<ToolCall> = {}) => toolStepKind(call(name, over));
  expect(kind("Read", { path: "a.go" })).toBe("read");
  expect(kind("Grep")).toBe("search");
  expect(kind("Glob")).toBe("search");
  expect(kind("WebSearch")).toBe("search");
  expect(kind("web_search")).toBe("search");
  expect(kind("Bash", { command: "go test" })).toBe("command");
  expect(kind("shell", { command: "ls" })).toBe("command");
  expect(kind("Edit", { path: "a.go", diff: "-a\n+b" })).toBe("edit");
  expect(kind("MultiEdit", { diff: "+x" })).toBe("edit");
  expect(kind("Write", { path: "a.go" })).toBe("edit");
  expect(kind("apply_patch", { path: "a.go" })).toBe("edit");
  // Todo updates are not file edits.
  expect(kind("TodoWrite")).toBe("other");
  expect(kind("todo_list")).toBe("other");
  expect(kind("Task")).toBe("other");
});

test("a line with a command is a command, and a line with a diff is an edit", () => {
  expect(toolStepKind(call("tool", { command: "make" }))).toBe("command");
  expect(toolStepKind(call("Whatever", { diff: "+x" }))).toBe("edit");
});

test("a tool line with no name, command, or diff stays a plain row", () => {
  expect(toolStepKind({ kind: "raw", text: "out", tool: { id: "x", status: "done" } })).toBeNull();
  expect(toolStepKind({ kind: "text", text: "hi" })).toBeNull();
});

test("'other' groups only with the same tool name", () => {
  const rows = groupToolSteps([call("Task"), call("Task"), call("TodoWrite"), call("TodoWrite")]);
  expect(rows.map((r) => (r.type === "step" ? `${r.kind}:${r.lines.length}` : "line"))).toEqual([
    "other:2",
    "other:2",
  ]);
});

test("read summary counts distinct files and names their shared directory", () => {
  const s = summaryOf([
    call("Read", { path: "internal/transport/a.go" }),
    call("Read", { path: "internal/transport/b.go" }),
    call("Read", { path: "internal/transport/a.go" }),
    call("Read", { path: "internal/transport/c.go" }),
    call("Read", { path: "internal/transport/d.go" }),
    call("Read", { path: "internal/transport/e.go" }),
    call("Read", { path: "internal/transport/f.go" }),
  ]);
  expect(s.text).toBe("Read 6 files in internal/transport");
});

test("read summary drops a worktree prefix and shortens a long absolute directory", () => {
  const dir = "/Users/me/projects/AgentTunnel.worktrees/feat-x-1a2b3c4d/agenttunnel/internal/transport";
  expect(
    summaryOf([call("Read", { path: `${dir}/a.go` }), call("Read", { path: `${dir}/b.go` })]).text,
  ).toBe("Read 2 files in …/internal/transport");
  const plain = "/Users/me/projects/agenttunnel/internal/transport";
  expect(summaryOf([call("Read", { path: `${plain}/a.go` }), call("Read", { path: `${plain}/b.go` })]).text).toBe(
    "Read 2 files in …/internal/transport",
  );
});

test("read summary omits the directory when the files do not share one", () => {
  const s = summaryOf([call("Read", { path: "a/x.go" }), call("Read", { path: "b/y.go" })]);
  expect(s.text).toBe("Read 2 files");
});

test("read summary omits a directory with nothing meaningful left", () => {
  const s = summaryOf([
    call("Read", { path: "/Users/me/projects/AgentTunnel.worktrees/feat-x-1a2b3c4d/a.go" }),
    call("Read", { path: "/Users/me/projects/AgentTunnel.worktrees/feat-x-1a2b3c4d/b.go" }),
  ]);
  expect(s.text).toBe("Read 2 files");
});

test("read summary counts calls with no path as their own file", () => {
  expect(summaryOf([call("Read"), call("Read")]).text).toBe("Read 2 files");
});

test("command, search, and other summaries count calls", () => {
  expect(summaryOf([call("Bash", { command: "go build" }), call("Bash", { command: "go test" }), call("Bash", { command: "ls" })]).text).toBe(
    "Ran 3 commands",
  );
  expect(summaryOf([call("Grep"), call("Glob")]).text).toBe("Ran 2 searches");
  expect(summaryOf([call("Task"), call("Task"), call("Task")]).text).toBe("3 Task calls");
});

test("edit summary sums the diffs that did not fail, and counts a failed edit", () => {
  const s = summaryOf([
    call("Edit", { path: "a.go", diff: "-old\n+new\n+more" }),
    call("Edit", { path: "b.go", diff: "+a\n+b" }),
    call("Edit", { path: "d.go", diff: "+zzz\n-q", status: "failed" }),
  ]);
  expect(s).toEqual({ text: "Edited 3 files (+4 −1) · 1 failed", failed: 1, stopped: 0 });
});

test("a Codex apply_patch step counts calls, not files, since the daemon sends only the first path", () => {
  // Two patches touching a.go+b.go+c.go and a.go+d.go: four files, but the
  // lines only name a.go, b.go's and d.go's first paths.
  expect(summaryOf([call("apply_patch", { path: "a.go" }), call("apply_patch", { path: "a.go" })]).text).toBe(
    "Made 2 edits",
  );
  expect(
    summaryOf([call("Edit", { path: "x.go", diff: "+a" }), call("apply_patch", { path: "a.go" })]).text,
  ).toBe("Made 2 edits (+1 −0)");
});

test("failed calls are counted in the summary, even when the step is otherwise done", () => {
  const s = summaryOf([call("Bash", { command: "a", status: "failed", exitCode: 1 }), call("Bash", { command: "b" })]);
  expect(s).toEqual({ text: "Ran 2 commands · 1 failed", failed: 1, stopped: 0 });
});

test("a call still running after its agent stopped is counted as stopped", () => {
  const lines = [
    call("Bash", { command: "a", status: "running" }),
    call("Bash", { command: "b", status: "running" }),
    call("Bash", { command: "c", status: "done" }),
  ];
  expect(summarizeStep("command", lines, false).text).toBe("Ran 3 commands");
  expect(summarizeStep("command", lines, true)).toEqual({ text: "Ran 3 commands · 2 stopped", failed: 0, stopped: 2 });
});

test("grouping is deterministic: the same lines always give the same rows and summaries", () => {
  const lines: Line[] = [];
  for (let i = 0; i < 50; i++) {
    lines.push(call("Read", { path: `internal/transport/f${i % 7}.go` }));
    if (i % 5 === 0) lines.push(text(`note ${i}`));
    if (i % 3 === 0) lines.push(call("Edit", { path: `x${i}.go`, diff: "+a" }));
  }
  const once = JSON.stringify(groupToolSteps(lines));
  expect(JSON.stringify(groupToolSteps(lines))).toBe(once);
  expect(groupToolSteps(lines).map((r) => r.index)).toEqual(
    groupToolSteps([...lines]).map((r) => r.index),
  );
});

test("a step holds the same line objects it was built from", () => {
  const a = call("Read", { path: "a.go" });
  const b = call("Read", { path: "b.go" });
  const [step] = groupToolSteps([a, b]);
  if (step.type !== "step") throw new Error("expected a step");
  expect(step.lines[0]).toBe(a);
  expect(step.lines[1]).toBe(b);
  expect(step.index).toBe(0);
});

test("a step keeps its row key while its head calls are trimmed off a full log", () => {
  // The live log holds 400 lines; each push drops the oldest.
  const CAP = 400;
  const log: Line[] = [];
  let prev = new Map<string, string>();
  const callKey = (l: Line) => l.tool!.id;
  const render = () => {
    const rows = groupToolSteps(log);
    const stable = stableRowKeys(rows, callKey, prev);
    prev = stable.next;
    return { rows, keys: stable.keys };
  };
  const push = (l: Line) => {
    log.push(l);
    if (log.length > CAP) log.shift();
    return render();
  };
  for (let i = 0; i < CAP; i++) log.push(call("Bash", { command: `c${i}` }));
  const { keys: [first] } = render();
  // The user opened the step; the state is held by its row key.
  const openState = new Map([[first, true]]);
  for (let i = 0; i < 3; i++) {
    const { rows, keys } = push(call("Bash", { command: `more ${i}` }));
    expect(rows).toHaveLength(1);
    expect(keys[0]).toBe(first);
    expect(openState.get(keys[0])).toBe(true);
  }
});

test("a lone card keeps its key when a second call turns it into a step", () => {
  let prev = new Map<string, string>();
  const callKey = (l: Line) => l.tool!.id;
  const a = call("Read", { path: "a.go" });
  const b = call("Read", { path: "b.go" });
  const alone = stableRowKeys(groupToolSteps([a]), callKey, prev);
  prev = alone.next;
  const grown = stableRowKeys(groupToolSteps([a, b]), callKey, prev);
  expect(grown.keys).toEqual(alone.keys);
});

test("separate rows get separate keys, and a key never repeats within one render", () => {
  const callKey = (l: Line) => l.tool?.id ?? l.text;
  const lines = [call("Read", { path: "a" }), call("Read", { path: "b" }), text("note"), call("Read", { path: "c" }), call("Read", { path: "d" })];
  const { keys } = stableRowKeys(groupToolSteps(lines), callKey, new Map());
  expect(new Set(keys).size).toBe(keys.length);
});
