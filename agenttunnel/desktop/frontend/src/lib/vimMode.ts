// Vim keybindings for the code editor. One preference, saved through the
// prefs store so every client of one daemon agrees. The editor's status bar
// and Settings both read and write it.

import { getPref, onPrefsChanged, setPref } from "./prefs";
import { createStore, useStoreField } from "./store";

const VIM_KEY = "at.editor.vim";

const vim = createStore({ on: getPref(VIM_KEY) === "1" });
const setOn = vim.setter("on");

// Another client changed it: follow, without saving it again.
onPrefsChanged((keys) => {
  if (keys.includes(VIM_KEY)) setOn(getPref(VIM_KEY) === "1");
});

export function setVimMode(on: boolean): void {
  setOn(on);
  setPref(VIM_KEY, on ? "1" : "0");
}

/** Whether vim keybindings are on (off by default). */
export function useVimMode(): boolean {
  return useStoreField(vim, "on");
}
