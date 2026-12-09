/**
 * Slash commands: the composer's `/name args` shortcuts. Pure data and matching,
 * no React. Every feature with a panel or a tab gets a command here, so the
 * popup is the feature index. Commands reuse the handlers App already has; a
 * command never starts or steers a turn.
 */

import { fuzzyScore } from "./fuzzy";

/** The main window's side panels, as the slash commands and shortcuts name them. */
export type AsideTabId = "agents" | "usage" | "inherited" | "diff" | "pr" | "stats" | "models" | "council";
export const ASIDE_META: Record<AsideTabId, { label: string; key: string }> = {
  agents: { label: "Agents", key: "A" },
  usage: { label: "Token usage", key: "U" },
  inherited: { label: "Inherited", key: "M" },
  diff: { label: "Diff", key: "D" },
  pr: { label: "Pull request", key: "P" },
  stats: { label: "Harness stats", key: "H" },
  models: { label: "Models", key: "L" },
  council: { label: "Council", key: "O" },
};

export type CenterTab = "chat" | "review" | "files" | "context" | "graph" | "board" | "p2p";

export type SlashCommand = {
  name: string;
  description: string;
  /** Right-aligned key hint, e.g. the panel's single-letter shortcut. */
  hint?: string;
  /** Argument placeholder. Present means the command takes text after its name. */
  args?: string;
  run: (arg: string) => void;
};

export type SlashActions<P extends string> = {
  panels: Record<P, { label: string; key: string }>;
  openPanel: (id: P) => void;
  setTab: (tab: CenterTab) => void;
  openSettings: () => void;
  openHelp: () => void;
  askBtw: (question: string) => void;
  toggleAutoMode: () => void;
  togglePeerMailbox: () => void;
  toggleRalph: () => void;
  stopTurn: () => void;
  newThread: () => void;
  saveDefaults: () => void;
  toggleCompact: () => void;
  toggleVimKeys: () => void;
  /** Splits the focused pane; the new pane shows the same thread. */
  splitPane: (side: "right" | "bottom") => void;
  closePane: () => void;
};

const CENTER_TABS: { tab: CenterTab; description: string }[] = [
  { tab: "chat", description: "Show the chat" },
  { tab: "review", description: "Show the review view" },
  { tab: "files", description: "Browse and edit this thread's files" },
  { tab: "context", description: "Show the thread's shared context" },
  { tab: "graph", description: "Show the agent graph" },
  { tab: "board", description: "Show the task board" },
  { tab: "p2p", description: "Show the agent-to-agent chat" },
];

export function buildCommands<P extends string>(a: SlashActions<P>): SlashCommand[] {
  const panels = (Object.keys(a.panels) as P[]).map<SlashCommand>((id) => ({
    name: id,
    description: `Open ${a.panels[id].label} in the side panel`,
    hint: a.panels[id].key,
    run: () => a.openPanel(id),
  }));
  const tabs = CENTER_TABS.map<SlashCommand>(({ tab, description }) => ({
    name: tab,
    description,
    run: () => a.setTab(tab),
  }));
  return [
    ...panels,
    ...tabs,
    {
      name: "btw",
      description: "Ask a side question; the answer shows apart from the running turn",
      args: "<question>",
      run: (arg) => a.askBtw(arg),
    },
    { name: "auto", description: "Toggle auto mode for this thread", run: () => a.toggleAutoMode() },
    { name: "peers", description: "Toggle agent-to-agent messages for this thread", run: () => a.togglePeerMailbox() },
    { name: "ralph", description: "Toggle the ralph loop: re-run a solo turn until it is done", run: () => a.toggleRalph() },
    { name: "stop", description: "Stop the turn running on this thread", run: () => a.stopTurn() },
    { name: "new", description: "Start a new thread in this project", run: () => a.newThread() },
    {
      name: "compact",
      description: "Hide the side panes and top bar for a clean composer",
      run: () => a.toggleCompact(),
    },
    {
      name: "split",
      description: "Split this view into two panes: right (default) or down",
      args: "right|down",
      run: (arg) => a.splitPane(arg.trim() === "down" ? "bottom" : "right"),
    },
    { name: "close-pane", description: "Close the focused pane; the other panes keep their threads", run: () => a.closePane() },
    { name: "vim", description: "Turn Vimium-style keys on or off (f hints, j/k scroll, g/G)", run: () => a.toggleVimKeys() },
    { name: "defaults", description: "Save this view as the default for new threads", run: () => a.saveDefaults() },
    { name: "settings", description: "Open settings", run: () => a.openSettings() },
    { name: "help", description: "Show the full reference: keys, commands and panels", run: () => a.openHelp() },
  ];
}

/** The partial command name being typed, or null when the composer is not in
 * slash mode (no leading "/", or the user already typed a space). */
export function slashQuery(input: string): string | null {
  if (!input.startsWith("/") || /\s/.test(input)) return null;
  return input.slice(1).toLowerCase();
}

/** Prefix matches first, then substring matches (both in registry order),
 * then fuzzy matches by score, so "/rvw" still finds /review. */
export function matchCommands(commands: SlashCommand[], query: string): SlashCommand[] {
  const prefix: SlashCommand[] = [];
  const contains: SlashCommand[] = [];
  const fuzzy: { cmd: SlashCommand; score: number }[] = [];
  for (const cmd of commands) {
    if (cmd.name.startsWith(query)) prefix.push(cmd);
    else if (cmd.name.includes(query)) contains.push(cmd);
    else if (query.length > 1) {
      const score = fuzzyScore(query, cmd.name);
      if (score !== null) fuzzy.push({ cmd, score });
    }
  }
  fuzzy.sort((a, b) => b.score - a.score);
  return prefix.concat(contains, fuzzy.map((f) => f.cmd));
}

/** Splits `/name rest` into its name and argument; null for anything else. */
export function parseSlash(text: string): { name: string; arg: string } | null {
  const m = /^\/(\S+)\s*([\s\S]*)$/.exec(text.trim());
  return m ? { name: m[1], arg: m[2].trim() } : null;
}
