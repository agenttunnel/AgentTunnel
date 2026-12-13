// One visual identity per thread mode: a fixed hue class and glyph for each of
// the four types, derived the same way everywhere it is shown.
// Run with: npm test (bun test tests, no extra dependencies).
import { expect, test } from "bun:test";
import { MODE_LABEL, MODE_MARK, modeIdentity } from "../src/lib/modeStyle";
import { modeOf, STAGES, type Mode } from "../src/lib/pipeline";

test("every mode has a distinct glyph and label", () => {
  expect(new Set(STAGES.map((m) => MODE_MARK[m])).size).toBe(STAGES.length);
  expect(new Set(STAGES.map((m) => MODE_LABEL[m])).size).toBe(STAGES.length);
});

test("the classes come from the thread's mode, with the daemon's fallbacks", () => {
  expect(modeIdentity({ id: "a", mode: "review" })).toBe("mode-identity mode-review");
  expect(modeIdentity({ id: "a", designRuntime: {} })).toBe("mode-identity mode-design");
  expect(modeIdentity({ id: "a", planRuntimes: [{}] })).toBe("mode-identity mode-plan");
  expect(modeIdentity({ id: "a", interview: true })).toBe("mode-identity mode-review");
  expect(modeIdentity({ id: "a" })).toBe("mode-identity mode-implement");
});

test("the glyph matches the mode it is derived from", () => {
  const t = { id: "a", mode: "plan" as Mode };
  expect(MODE_MARK[modeOf(t)]).toBe(MODE_MARK.plan);
});
