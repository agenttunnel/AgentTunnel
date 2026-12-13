// The launcher overlay's list: pure data, no React. Typing is a prompt as much
// as a search, so a non-empty query offers to start a thread with it, to hand
// it to the master orchestrator, then the threads it matches. A leading "/"
// lists slash commands instead. An empty query shows every live thread, most
// urgent first: what wants the user leads, then what finished since they last
// looked, then what is still running.

import { ASIDE_META, buildCommands, matchCommands, type AsideTabId, type SlashCommand } from "./commands";
import type { LaunchMode } from "./launch";
import { GENERAL_PROJECT, threadSearchScore } from "./threads";
import { threadStatus, type ThreadStatus } from "./threadStatus";

/** The thread.list fields the launcher reads. */
export type OverlayThread = {
  id: string;
  title: string;
  projectId?: string;
  general?: boolean;
  firstPrompt?: string;
  archived?: boolean;
  messages: number;
  runningAgents?: number;
  pendingQuestions?: number;
  waiting?: unknown;
  unseen?: boolean;
  draft?: boolean;
  updatedAt?: string;
  agents?: number;
  parentThreadId?: string;
  worktree?: { path?: string; branch?: string } | null;
};

export type OverlayProject = { id: string; name: string; path?: string };

export type ThreadItem = {
  kind: "thread";
  key: string;
  thread: OverlayThread;
  project?: OverlayProject;
  status: ThreadStatus;
};

export type OverlayItem =
  | { kind: "new"; key: string; prompt: string }
  | { kind: "project"; key: string; project: OverlayProject; prompt: string }
  | { kind: "master"; key: string; prompt: string }
  | { kind: "command"; key: string; command: SlashCommand; arg: string }
  | ThreadItem;

/** A titled run of rows. An untitled section is the plain list. */
export type OverlaySection = { key: string; title?: string; items: OverlayItem[] };

/** How many rows the launcher shows; the rest are one more keystroke away. */
export const OVERLAY_LIMIT = 40;

const URGENCY: Record<ThreadStatus, number> = {
  deciding: 0,
  asking: 0,
  unseen: 1,
  running: 2,
  scheduled: 3,
  draft: 4,
  new: 4,
  idle: 4,
};

/**
 * The project a new prompt lands in: the one the newest thread belongs to
 * (thread.list is newest first), else the first project.
 */
export function preferredProject(threads: OverlayThread[], projects: OverlayProject[]): OverlayProject | undefined {
  const byId = new Map(projects.map((p) => [p.id, p]));
  for (const t of threads) {
    const p = t.projectId ? byId.get(t.projectId) : undefined;
    if (p && !t.archived) return p;
  }
  return projects[0];
}

/** The projects a prompt can start in, the preferred one first. */
function projectsFor(projects: OverlayProject[], threads: OverlayThread[]): OverlayProject[] {
  const preferred = preferredProject(threads, projects);
  return [...(preferred ? [preferred] : []), ...projects.filter((p) => p !== preferred)];
}

/**
 * The launcher's rows, grouped for rendering. An empty query is one untitled
 * section of live threads. A query leads with one "start a thread" row, then
 * the orchestrator, then the threads it matches, best match first. Choosing
 * the start row opens the project picker (see projectSections).
 */
export function overlaySections(
  query: string,
  projects: OverlayProject[],
  threads: OverlayThread[],
  limit = OVERLAY_LIMIT,
): OverlaySection[] {
  const byId = new Map(projects.map((p) => [p.id, p]));
  const row = (t: OverlayThread): ThreadItem => ({
    kind: "thread",
    key: `thread:${t.id}`,
    thread: t,
    project: t.general ? GENERAL_PROJECT : t.projectId ? byId.get(t.projectId) : undefined,
    status: threadStatus(t),
  });
  const live = threads.filter((t) => !t.archived);
  const prompt = query.trim();

  if (prompt === "") {
    // Array.sort is stable, so equal urgency keeps the daemon's newest-first order.
    const items = live
      .map(row)
      .sort((a, b) => URGENCY[a.status] - URGENCY[b.status])
      .slice(0, limit);
    return items.length > 0 ? [{ key: "threads", items }] : [];
  }

  const matches = live
    .flatMap((t) => {
      const project = t.projectId ? byId.get(t.projectId) : undefined;
      const score = threadSearchScore(t, prompt, project?.name);
      return score === null ? [] : [{ item: row(t), score }];
    })
    .sort((a, b) => b.score - a.score)
    .map((m) => m.item);

  const sections: OverlaySection[] = [];
  let left = limit;
  if (projects.length > 0 && left > 0) {
    left--;
    sections.push({ key: "start", title: "Start a thread", items: [{ kind: "new", key: "new", prompt }] });
  }
  if (left > 0) {
    left--;
    sections.push({ key: "master", title: "Orchestrator", items: [{ kind: "master", key: "master", prompt }] });
  }
  if (matches.length > 0 && left > 0) {
    sections.push({ key: "matches", title: "Threads", items: matches.slice(0, left) });
  }
  return sections;
}

/**
 * The project picker, shown once a prompt is started: the projects it can land
 * in, narrowed by `filter` (what is typed now), the preferred project first.
 */
export function projectSections(
  filter: string,
  prompt: string,
  projects: OverlayProject[],
  threads: OverlayThread[],
): OverlaySection[] {
  const needle = filter.trim().toLowerCase();
  const items = projectsFor(projects, threads)
    .filter((p) => p.name.toLowerCase().includes(needle))
    .map<OverlayItem>((project) => ({ kind: "project", key: `project:${project.id}`, project, prompt }));
  return items.length > 0 ? [{ key: "projects", title: `Start “${prompt}” in`, items }] : [];
}

/**
 * The rows for a "/" query. While the name is still being typed every matching
 * command is offered; once a space follows the name, only that command is,
 * carrying the rest of the line as its argument. `target` names the thread the
 * commands act on, for the section title.
 */
export function commandSections(query: string, commands: SlashCommand[], target?: string): OverlaySection[] {
  const m = /^\/(\S*)(\s+([\s\S]*))?$/.exec(query.trimStart());
  if (!m) return [];
  const name = m[1].toLowerCase();
  const typedArg = m[2] !== undefined;
  const found = typedArg ? commands.filter((c) => c.name === name) : matchCommands(commands, name);
  const items = found.map<OverlayItem>((command) => ({
    kind: "command",
    key: `cmd:${command.name}`,
    command,
    arg: typedArg ? (m[3] ?? "").trim() : "",
  }));
  if (items.length === 0) return [];
  return [{ key: "commands", title: target ? `Commands · ${target}` : "Commands", items }];
}

/** What the launcher's slash commands do, read when a command runs. Thread
 * actions act on the open or highlighted thread; `forward` hands a main-window
 * command (a panel, a tab, a layout toggle) to the desktop app, which opens
 * that thread and runs it there. */
export type LauncherActions = {
  forward: (command: string, arg: string) => void;
  stop: () => void;
  toggleAuto: () => void;
  togglePeers: () => void;
  toggleRalph: () => void;
  btw: (question: string) => void;
  newThread: (prompt: string) => void;
  /** Opens the start view with a mode preselected and the prompt carried in;
   * no project picks one yet. */
  start: (mode: LaunchMode, prompt: string) => void;
  rename: (title: string) => void;
  archive: () => void;
  remove: () => void;
  master: (text: string) => void;
};

/** Commands the launcher runs itself; every other composer command is forwarded. */
const LOCAL = new Set(["btw", "auto", "peers", "stop", "new"]);

/**
 * What a `/start` line asks for: an optional mode as its first word, and the
 * rest as the first prompt. `/start` cannot delegate to `/plan`, `/design` or
 * `/review` because those are the composer's own panel and tab commands, so a
 * mode travels as its argument instead. A first word that names no mode is the
 * prompt, so `/start fix the build` still works.
 */
export function parseStartArg(arg: string): { mode: LaunchMode; prompt: string } {
  const trimmed = arg.trim();
  const [word = "", ...rest] = trimmed.split(/\s+/);
  if (word === "implement" || word === "plan" || word === "design" || word === "review") {
    return { mode: word, prompt: rest.join(" ") };
  }
  return { mode: "implement", prompt: trimmed };
}

/**
 * The launcher's slash commands: every composer command, so "/" means the same
 * thing in both places, plus thread controls only the launcher needs. Without
 * a desktop window to forward to (`canForward` false) the window commands are
 * left out rather than offered and failing.
 */
export function launcherCommands(a: () => LauncherActions, canForward: boolean): SlashCommand[] {
  const fwd = (name: string) => () => a().forward(name, "");
  const composer = buildCommands<AsideTabId>({
    panels: ASIDE_META,
    openPanel: (id) => a().forward(id, ""),
    setTab: (tab) => a().forward(tab, ""),
    openSettings: fwd("settings"),
    openHelp: fwd("help"),
    askBtw: (q) => a().btw(q),
    toggleAutoMode: () => a().toggleAuto(),
    togglePeerMailbox: () => a().togglePeers(),
    toggleRalph: () => a().toggleRalph(),
    stopTurn: () => a().stop(),
    newThread: () => a().newThread(""),
    saveDefaults: fwd("defaults"),
    toggleCompact: fwd("compact"),
    toggleVimKeys: fwd("vim"),
    splitPane: (side) => a().forward("split", side === "bottom" ? "down" : "right"),
    closePane: fwd("close-pane"),
  }).flatMap<SlashCommand>((c) => {
    if (c.name === "new") {
      // Runs on Enter with no argument: it opens the start view, which is where
      // the prompt is typed anyway.
      return [{ ...c, description: "Start a thread with this prompt", args: "prompt", run: (p) => a().newThread(p) }];
    }
    if (LOCAL.has(c.name)) return [c];
    return canForward ? [{ ...c, hint: "app" }] : [];
  });
  return [
    {
      name: "start",
      description: "Start a thread: pick a project, a mode and its model config",
      args: "[mode] prompt",
      run: (arg) => {
        const { mode, prompt } = parseStartArg(arg);
        a().start(mode, prompt);
      },
    },
    {
      name: "master",
      description: "Ask the master orchestrator: it can start, steer, stop and rename threads",
      args: "<message>",
      run: (text) => a().master(text),
    },
    ...composer,
    { name: "rename", description: "Rename this thread", args: "<title>", run: (t) => a().rename(t) },
    { name: "archive", description: "Archive this thread", run: () => a().archive() },
    { name: "delete", description: "Delete this thread (run twice to confirm)", run: () => a().remove() },
  ];
}

/** The rows in the order they are drawn, for keyboard selection. */
export function overlayItems(sections: OverlaySection[]): OverlayItem[] {
  return sections.flatMap((s) => s.items);
}

/** The newest reply from the thread's lead, for the launcher's thread view. */
export function lastReply(messages: { author: string; text: string }[] | null | undefined): string | undefined {
  if (!messages) return undefined;
  for (let i = messages.length - 1; i >= 0; i--) {
    const m = messages[i];
    if (m.author === "orchestrator" || m.author === "solo") return m.text;
  }
  return undefined;
}

/** The launcher's progress readout for one thread: the plan checklist and the
 * agent roster, both from the list row until thread.get lands. */
export type OverlayProgress = {
  tasksDone: number;
  tasksTotal: number;
  agentsRunning: number;
  agentsDone: number;
  agentsFailed: number;
  agentsTotal: number;
};

type ProgressAgent = { status?: string };

export function overlayProgress(
  row: Pick<OverlayThread, "runningAgents" | "agents"> | undefined,
  detail: {
    tasks?: { status?: string }[] | null;
    agents?: Record<string, ProgressAgent> | null;
  } | null | undefined,
): OverlayProgress {
  const tasks = detail?.tasks ?? [];
  const agents = detail?.agents ? Object.values(detail.agents) : [];
  let running = 0;
  let done = 0;
  let failed = 0;
  for (const a of agents) {
    if (a.status === "running") running++;
    else if (a.status === "succeeded") done++;
    else if (a.status === "failed" || a.status === "cancelled") failed++;
  }
  return {
    tasksDone: tasks.filter((x) => x.status === "done").length,
    tasksTotal: tasks.length,
    // The list row counts pending and running agents, so it is the honest
    // live number until the detail lands.
    agentsRunning: detail ? running : (row?.runningAgents ?? 0),
    agentsDone: done,
    agentsFailed: failed,
    agentsTotal: detail ? agents.length : (row?.agents ?? 0),
  };
}

/** The status counts the head shows, so the user sees what wants them before
 * reading a single row. deciding folds into the asking count: both mean
 * "needs you", so the head shows one number for it. */
export function overlayCounts(items: { status: ThreadStatus }[]): { asking: number; running: number; unseen: number } {
  let asking = 0;
  let running = 0;
  let unseen = 0;
  for (const i of items) {
    if (i.status === "asking" || i.status === "deciding") asking++;
    else if (i.status === "running") running++;
    else if (i.status === "unseen") unseen++;
  }
  return { asking, running, unseen };
}
