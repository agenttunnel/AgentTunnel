import { describe, expect, test } from "bun:test";
import {
  FAVORITES_TAB,
  modelLabel,
  parseFavorites,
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
});
