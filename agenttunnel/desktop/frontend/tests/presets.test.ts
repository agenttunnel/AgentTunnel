// Saved thread setups: what a preset reads from a thread, what survives a
// round trip through an export, and how imports merge by name.
// Run with: npm test (bun test tests, no extra dependencies).

// presets.ts loads prefs, which listens on window and reads
// window.localStorage at import time. Only those hooks are needed, so a stub
// stands in for the import and stays for the file.
const g = globalThis as { window?: unknown };
const store = new Map<string, string>();
g.window = {
  addEventListener() {},
  removeEventListener() {},
  localStorage: {
    getItem: (k: string) => store.get(k) ?? null,
    setItem: (k: string, v: string) => void store.set(k, v),
    removeItem: (k: string) => void store.delete(k),
  },
};
const {
  exportPresets,
  loadPresets,
  mergePresets,
  parsePresets,
  presetFromThread,
  savePresets,
  touchedLeads,
} = await import("../src/lib/presets");
import { beforeEach, expect, test } from "bun:test";
import type { PresetThread, ThreadPreset } from "../src/lib/presets";

beforeEach(() => store.clear());

const solo: PresetThread = { soloRuntime: { harness: "claude", model: "opus" } };
const design: PresetThread = { designRuntime: { harness: "codex" } };
const plan: PresetThread = { planRuntimes: [{ harness: "claude" }, { harness: "codex" }] };
const review: PresetThread = { soloRuntime: { harness: "claude" }, interview: true, reviewAgents: 3 };
const team: PresetThread = { leadRuntimes: [{}, { harness: "codex" }, { model: "opus" }] };
const plain: PresetThread = {};

test("a preset reads the mode a thread is in", () => {
  expect(presetFromThread("Solo Claude", solo)?.mode).toBe("solo");
  expect(presetFromThread("Designer", design)?.mode).toBe("design");
  expect(presetFromThread("Panel", plan)?.mode).toBe("plan");
  expect(presetFromThread("Review", review)?.mode).toBe("review");
  expect(presetFromThread("Team", team)?.mode).toBe("team");
});

test("a thread with nothing chosen is nothing to save", () => {
  expect(presetFromThread("Empty", plain)).toBeNull();
});

test("a solo preset carries its runtime, a review its reviewer count", () => {
  const p = presetFromThread("Solo Claude", solo)!;
  expect(p.runtime).toEqual({ harness: "claude", model: "opus" });
  const r = presetFromThread("Review", review)!;
  expect(r.runtime).toEqual({ harness: "claude" });
  expect(r.interview).toBe(3);
});

test("a team preset saves only the leads the user picked a harness or model for", () => {
  const p = presetFromThread("Team", team)!;
  expect(p.runtimes).toEqual([{ harness: "codex" }, { model: "opus" }]);
  expect(touchedLeads([{ harness: "a" }, {}, { model: "b" }, { variant: "x" }])).toEqual([
    { harness: "a" },
    { model: "b" },
  ]);
});

test("saved presets reload, sorted by name", () => {
  savePresets([presetFromThread("Zed", solo)!, presetFromThread("Alpha", design)!]);
  expect(loadPresets().map((p) => p.name)).toEqual(["Alpha", "Zed"]);
});

test("an export round-trips through parse", () => {
  const list = [presetFromThread("Solo Claude", solo)!, presetFromThread("Team", team)!];
  expect(parsePresets(exportPresets(list))).toEqual(list);
});

test("parsing rejects what is not a preset file", () => {
  expect(() => parsePresets("not json")).toThrow(/not a preset file/);
  expect(() => parsePresets('{"version":1,"presets":[]}')).toThrow(/no usable presets/);
  expect(() => parsePresets("[]")).toThrow(/no usable presets/);
});

test("a broken preset is dropped rather than the whole file", () => {
  const one = presetFromThread("Solo Claude", solo)!;
  const doc = JSON.stringify({ version: 1, presets: [one, { id: 5, name: 42 }] });
  expect(parsePresets(doc)).toEqual([one]);
});

test("importing replaces same-named presets and re-ids collisions", () => {
  const saved: ThreadPreset[] = [
    { id: "p1", name: "Solo Claude", mode: "solo", createdAt: "a" },
    { id: "p2", name: "Team", mode: "team", createdAt: "b" },
  ];
  const incoming: ThreadPreset[] = [
    { id: "p9", name: "Solo Claude", mode: "solo", runtime: { harness: "pi" }, createdAt: "c" },
    { id: "p2", name: "Design", mode: "design", createdAt: "d" },
  ];
  const out = mergePresets(saved, incoming);
  expect(out.names).toEqual(["Solo Claude", "Design"]);
  const byName = new Map(out.list.map((p) => [p.name, p]));
  expect(byName.get("Solo Claude")?.runtime).toEqual({ harness: "pi" });
  expect(byName.get("Team")).toBeDefined();
  expect(byName.get("Design")?.id).not.toBe("p2");
  expect(out.list).toHaveLength(3);
});
