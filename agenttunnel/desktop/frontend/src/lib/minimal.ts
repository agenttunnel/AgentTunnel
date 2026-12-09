// Minimal mode: the thread list, the chat, and the composer, nothing else.
// Everything else is a module the user turns back on one by one in Settings.
// Off modules are not rendered at all, so they cost no work either. The
// choice is saved through the prefs store, so every client of one daemon
// shows the same layout.

import { getPref, onPrefsChanged, setPref } from "./prefs";
import { createStore, useStoreField } from "./store";

export type MinimalModule =
  | "review"
  | "files"
  | "graph"
  | "p2p"
  | "board"
  | "details"
  | "status"
  | "headerActions"
  | "nextStep"
  | "titleTools"
  | "sidebarFooter";

/** Settings lists the modules in this order, grouped by where they live. */
export const MINIMAL_MODULES: { id: MinimalModule; group: string; label: string; note: string }[] = [
  { id: "review", group: "Thread tabs", label: "Review", note: "The working-tree diff with line comments." },
  { id: "files", group: "Thread tabs", label: "Files", note: "Browse and edit the thread's files." },
  { id: "graph", group: "Thread tabs", label: "Graph", note: "The live agent graph." },
  { id: "p2p", group: "Thread tabs", label: "P2P", note: "Messages agents send each other." },
  { id: "board", group: "Thread tabs", label: "Board", note: "Tasks and agents as a kanban board." },
  { id: "details", group: "Panels", label: "Panels", note: "The panel tabs beside the thread tabs: agents, usage, diff, PR, models." },
  { id: "status", group: "Chat header", label: "Team status", note: "The running and done counts above the chat." },
  { id: "headerActions", group: "Chat header", label: "Project board and peer chat", note: "The project board button and the peer chat switch." },
  { id: "nextStep", group: "Chat", label: "Next-step suggestions", note: "Review and pull request prompts after a turn." },
  { id: "titleTools", group: "Window", label: "Title bar tools", note: "Undo and redo, update notices, the palette button." },
  { id: "sidebarFooter", group: "Window", label: "Sidebar footer", note: "Usage limits and remote access." },
];

const ON_KEY = "at.minimal";
const MODULES_KEY = "at.minimal.modules";

function loadModules(): MinimalModule[] {
  try {
    const raw = JSON.parse(getPref(MODULES_KEY) ?? "[]");
    if (Array.isArray(raw)) return MINIMAL_MODULES.map((m) => m.id).filter((id) => raw.includes(id));
  } catch {
    /* corrupt: start with every module off */
  }
  return [];
}

const minimal = createStore({
  on: getPref(ON_KEY) === "1",
  modules: loadModules(),
});
const setOn = minimal.setter("on");
const setModules = minimal.setter("modules");

// Another client changed the layout: follow it, without saving it again.
onPrefsChanged((keys) => {
  if (!keys.includes(ON_KEY) && !keys.includes(MODULES_KEY)) return;
  setOn(getPref(ON_KEY) === "1");
  setModules(loadModules());
});

export function setMinimal(on: boolean): void {
  setOn(on);
  setPref(ON_KEY, on ? "1" : "0");
}

export function setMinimalModule(id: MinimalModule, enabled: boolean): void {
  setModules((prev) => {
    const next = MINIMAL_MODULES.map((m) => m.id).filter((m) => (m === id ? enabled : prev.includes(m)));
    setPref(MODULES_KEY, JSON.stringify(next));
    return next;
  });
}

/** The layout's view of minimal mode: `on`, and `shows(id)`, which is true
 * for every module while minimal mode is off. */
export function useMinimal() {
  const on = useStoreField(minimal, "on");
  const modules = useStoreField(minimal, "modules");
  return { on, modules, shows: (id: MinimalModule) => !on || modules.includes(id) };
}
