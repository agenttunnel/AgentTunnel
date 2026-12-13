// Groups a log's tool calls into steps. A run of two or more consecutive calls
// of one kind (same agent, and for "other" the same tool name) becomes one
// step with a one-line summary; anything else stays a plain row. Pure and
// deterministic: the same lines always give the same rows.

import { parseToolDiff, type ToolCall } from "./toolCalls";

export type StepKind = "read" | "search" | "command" | "edit" | "other";

/** What grouping reads from a log line. */
export type StepLine = { kind: string; agentId?: string; tool?: ToolCall };

export type ToolRow<T> =
  | { type: "line"; index: number; line: T }
  | { type: "step"; index: number; kind: StepKind; lines: T[] };

// Harness tool names, lower-cased. Claude: Read, Grep, Glob, Bash, Edit, Write,
// MultiEdit, WebSearch. Codex: shell, apply_patch, web_search. Others come
// through the generic driver (opencode, Pi, Command Code). TodoWrite and
// todo_list are not in any set: they are "other".
const READ = new Set(["read", "read_file", "view", "cat"]);
const SEARCH = new Set(["grep", "glob", "ls", "list", "find", "search", "web_search", "websearch"]);
const COMMAND = new Set(["bash", "shell", "run", "run_command", "bash_command", "exec"]);
const EDIT = new Set([
  "edit",
  "multiedit",
  "multi_edit",
  "edit_file",
  "write",
  "write_file",
  "create_file",
  "str_replace",
  "str_replace_based_edit_tool",
  "apply_patch",
  "patch",
]);

/** The step a tool line belongs to, or null when it stays a plain card: a
 *  result whose call is gone has no name, command, or diff to classify by. */
export function toolStepKind(line: StepLine): StepKind | null {
  const tool = line.tool;
  if (!tool) return null;
  if (tool.command) return "command";
  if (tool.diff) return "edit";
  const name = (tool.name ?? "").toLowerCase();
  if (!name) return null;
  if (READ.has(name)) return "read";
  if (SEARCH.has(name)) return "search";
  if (COMMAND.has(name)) return "command";
  if (EDIT.has(name)) return "edit";
  return "other";
}

/** Groups lines into rows in one pass. A run of two or more same-kind calls
 *  from one agent is a step; any other line ends the run. `index` is the
 *  position of the row's first line in `lines`. */
export function groupToolSteps<T extends StepLine>(lines: readonly T[]): ToolRow<T>[] {
  const rows: ToolRow<T>[] = [];
  let kind: StepKind | null = null;
  let name = "";
  let agentId: string | undefined;
  let run: T[] = [];
  let start = 0;

  const flush = () => {
    if (run.length === 1) rows.push({ type: "line", index: start, line: run[0] });
    else if (run.length > 1) rows.push({ type: "step", index: start, kind: kind!, lines: run });
    run = [];
    kind = null;
  };

  for (let i = 0; i < lines.length; i++) {
    const line = lines[i];
    const k = toolStepKind(line);
    if (k === null) {
      flush();
      rows.push({ type: "line", index: i, line });
      continue;
    }
    const n = k === "other" ? (line.tool?.name ?? "") : "";
    if (run.length > 0 && k === kind && n === name && line.agentId === agentId) {
      run.push(line);
      continue;
    }
    flush();
    kind = k;
    name = n;
    agentId = line.agentId;
    run = [line];
    start = i;
  }
  flush();
  return rows;
}

export type StepSummary = {
  /** One line: "Read 6 files in internal/transport · 1 failed". */
  text: string;
  failed: number;
  /** Calls still marked running after their agent stopped. */
  stopped: number;
};

/** A step's one-line summary. `stopped` says whether the step's agent has
 *  stopped, which decides if a call still marked running never finished. */
export function summarizeStep(kind: StepKind, lines: readonly StepLine[], stopped: boolean): StepSummary {
  let failed = 0;
  let stoppedCalls = 0;
  for (const l of lines) {
    if (l.tool?.status === "failed") failed++;
    else if (stopped && l.tool?.status === "running") stoppedCalls++;
  }
  const n = lines.length;
  let text: string;
  switch (kind) {
    case "read": {
      const { files, dir } = fileSet(lines);
      text = `Read ${files} ${noun(files, "file", "files")}${dir ? ` in ${dir}` : ""}`;
      break;
    }
    case "edit": {
      // A Codex apply_patch carries only its first path, so a file count
      // would undercount a multi-file patch. Count the calls instead.
      const { add, del } = diffTotals(lines);
      if (lines.some(isPatch)) {
        text = `Made ${n} ${noun(n, "edit", "edits")}`;
      } else {
        const { files } = fileSet(lines);
        text = `Edited ${files} ${noun(files, "file", "files")}`;
      }
      if (add > 0 || del > 0) text += ` (+${add} −${del})`;
      break;
    }
    case "search":
      text = `Ran ${n} ${noun(n, "search", "searches")}`;
      break;
    case "command":
      text = `Ran ${n} ${noun(n, "command", "commands")}`;
      break;
    case "other":
      text = `${n} ${lines[0]?.tool?.name ?? "tool"} ${noun(n, "call", "calls")}`;
      break;
  }
  const parts = [text];
  if (failed > 0) parts.push(`${failed} failed`);
  if (stoppedCalls > 0) parts.push(`${stoppedCalls} stopped`);
  return { text: parts.join(" · "), failed, stopped: stoppedCalls };
}

/** +/− line counts of a diff, the one place that reads a diff's add/delete lines. */
export function diffStats(diff: string): { add: number; del: number } {
  let add = 0;
  let del = 0;
  for (const l of parseToolDiff(diff)) {
    if (l.kind === "add") add++;
    else if (l.kind === "delete") del++;
  }
  return { add, del };
}

function isPatch(l: StepLine): boolean {
  return (l.tool?.name ?? "").toLowerCase() === "apply_patch";
}

/** Totals over the edits that did not fail: a failed edit changed nothing. */
function diffTotals(lines: readonly StepLine[]): { add: number; del: number } {
  let add = 0;
  let del = 0;
  for (const l of lines) {
    const diff = l.tool?.diff;
    if (!diff || l.tool?.status === "failed") continue;
    const s = diffStats(diff);
    add += s.add;
    del += s.del;
  }
  return { add, del };
}

/** Distinct files touched by the calls, and the directory they all share (if
 *  there is one). A call with no path counts as its own file. */
function fileSet(lines: readonly StepLine[]): { files: number; dir: string } {
  const paths = new Set<string>();
  let pathless = 0;
  for (const l of lines) {
    const p = l.tool?.path;
    if (p) paths.add(p);
    else pathless++;
  }
  const dirs = new Set<string>();
  for (const p of paths) dirs.add(dirOf(strip(p)));
  const dir = dirs.size === 1 ? tail([...dirs][0]) : "";
  return { files: paths.size + pathless, dir };
}

/** A worktree path shown relative to its worktree: the part of an absolute
 *  path up to `<repo>.worktrees/<name>/` is dropped. */
function strip(path: string): string {
  return path.replace(/^.*\.worktrees\/[^/]+\//, "");
}

function dirOf(path: string): string {
  const i = path.lastIndexOf("/");
  return i < 0 ? "" : path.slice(0, i);
}

/** The last two segments of a long directory, so a summary stays short. */
function tail(dir: string): string {
  if (dir === "" || dir === "." || dir === "/") return "";
  const segments = dir.split("/").filter(Boolean);
  return segments.length > 2 ? `…/${segments.slice(-2).join("/")}` : dir;
}

function noun(n: number, one: string, many: string): string {
  return n === 1 ? one : many;
}

/** A stable React key for each row. A row keeps the key of an earlier row
 *  that shares a call with it, so a step survives its head calls being
 *  trimmed and a lone card keeps its key when a run forms around it. `prev`
 *  maps each call's key to its row key from the last render, and the result
 *  holds only the current rows, so it never outgrows the log. */
export function stableRowKeys<T extends StepLine>(
  rows: readonly ToolRow<T>[],
  callKey: (l: T) => string,
  prev: ReadonlyMap<string, string>,
): { keys: string[]; next: Map<string, string> } {
  const keys: string[] = [];
  const next = new Map<string, string>();
  const used = new Set<string>();
  for (const row of rows) {
    const members = row.type === "step" ? row.lines : [row.line];
    const first = members[0];
    // Plain text and raw lines are keyed by their own id.
    if (first.tool === undefined) {
      keys.push(callKey(first));
      continue;
    }
    let key = members.map((l) => prev.get(callKey(l))).find((k) => k !== undefined && !used.has(k));
    if (key === undefined) key = (row.type === "step" ? "step:" : "") + callKey(first);
    used.add(key);
    for (const l of members) next.set(callKey(l), key);
    keys.push(key);
  }
  return { keys, next };
}
