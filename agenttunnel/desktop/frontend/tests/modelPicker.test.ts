import { describe, expect, test } from "bun:test";
import {
  FAVORITES_TAB,
  initialTab,
  levelsEnabled,
  modelLabel,
  parseFavorites,
  pickerRail,
  pickerRows,
  toggleFavorite,
  type PickerQuery,
} from "../src/lib/modelPicker";

const base: PickerQuery = {
  tab: "claude",
  query: "",
  harnesses: ["claude", "codex"],
  models: { claude: ["claude-opus-5-5"], codex: ["gpt-x"] },
  favorites: [{ harness: "codex", model: "gpt-x" }, { harness: "pi", model: "off-list" }],
  current: null,
};
const ids = (q: Partial<PickerQuery>) => pickerRows({ ...base, ...q }).map((r) => `${r.harness}:${r.model}`);

describe("model picker", () => {
  test("names claude ids and leaves others alone", () => {
    expect(modelLabel("claude-opus-5-5")).toBe("Claude Opus 5.5");
    expect(modelLabel("claude-haiku-5-20260101")).toBe("Claude Haiku 5");
    expect(modelLabel("deepseek/v4")).toBe("deepseek/v4");
    expect(modelLabel("")).toBe("Default model");
  });

  test("a harness tab lists its default and models, plus an unlisted current one", () => {
    expect(ids({})).toEqual(["claude:", "claude:claude-opus-5-5"]);
    expect(ids({ current: { harness: "claude", model: "mine" } })).toEqual([
      "claude:",
      "claude:mine",
      "claude:claude-opus-5-5",
    ]);
  });

  test("a search spans harnesses and matches the shown name", () => {
    expect(ids({ query: "opus 5.5" })).toEqual(["claude:claude-opus-5-5"]);
    expect(ids({ query: "gpt" })).toEqual(["codex:gpt-x"]);
  });

  test("favorites skip harnesses that are not listed", () => {
    expect(ids({ tab: FAVORITES_TAB })).toEqual(["codex:gpt-x"]);
  });

  test("favorites round-trip model ids containing a colon", () => {
    const ref = { harness: "opencode", model: "router/m:free" };
    expect(parseFavorites(JSON.stringify(["opencode:router/m:free", 3, "bad"]))).toEqual([ref]);
    expect(toggleFavorite([ref], ref)).toEqual([]);
    expect(parseFavorites("nope")).toEqual([]);
  });

  // The rail and the tab the popover opens on are the behaviour change under
  // review, extracted so they can be pinned without a DOM.
  test("the rail offers only the harnesses it was given", () => {
    expect(pickerRail(["opencode", "pi"])).toEqual(["opencode", "pi"]);
    expect(pickerRail(["opencode", "pi"])).not.toContain("claude");
  });

  test("the initial tab falls back past a disabled current harness", () => {
    expect(initialTab("claude", ["opencode", "pi"])).toBe("opencode");
    expect(initialTab("pi", ["opencode", "pi"])).toBe("pi");
    expect(initialTab("", ["opencode", "pi"])).toBe("opencode");
    expect(initialTab("claude", [])).toBe(FAVORITES_TAB);
  });

  test("reasoning levels are off for a harness outside the rail", () => {
    expect(levelsEnabled("claude", ["opencode", "pi"])).toBe(false);
    expect(levelsEnabled("pi", ["opencode", "pi"])).toBe(true);
    expect(levelsEnabled("", ["opencode", "pi"])).toBe(false);
  });

  test("a stale tab whose harness left the list shows no rows", () => {
    expect(ids({ tab: "claude", harnesses: ["opencode", "pi"] })).toEqual([]);
    expect(ids({ tab: "codex", harnesses: ["opencode", "pi"] })).toEqual([]);
  });
});
