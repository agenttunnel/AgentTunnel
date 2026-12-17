import { describe, expect, test } from "bun:test";
import {
  autopilotRows,
  enabledCount,
  removeAutopilot,
  setAutopilotNote,
  toggleAutopilot,
} from "../src/lib/autopilotModels";
import type { AutopilotModelView } from "../src/lib/appTypes";

const models = { claude: ["claude-opus-5-5", "claude-haiku-5"] };
const order = ["claude", "codex"];
const rows = (value: AutopilotModelView[]) =>
  autopilotRows({ value, models, harnessOrder: order }).map(
    (r) => `${r.harness}:${r.model}${r.saved ? (r.disabled ? "+off" : "+on") : ""}`,
  );

describe("autopilot models", () => {
  test("rows list every harness's default and models, plus saved-but-unlisted ones", () => {
    const value: AutopilotModelView[] = [
      { harness: "claude", model: "mine" },
      { harness: "opencode", model: "glm", note: "kept" },
    ];
    expect(rows(value)).toEqual([
      "claude:",
      "claude:claude-opus-5-5",
      "claude:claude-haiku-5",
      "claude:mine+on",
      "codex:",
      "opencode:",
      "opencode:glm+on",
    ]);
  });

  test("toggling a saved model switches it off without deleting it, note kept", () => {
    const value: AutopilotModelView[] = [
      { harness: "claude", model: "claude-opus-5-5", note: "hard problems" },
    ];
    const off = toggleAutopilot(value, "claude", "claude-opus-5-5");
    expect(off).toEqual([
      { harness: "claude", model: "claude-opus-5-5", note: "hard problems", disabled: true },
    ]);
    expect(enabledCount(off)).toBe(0);
    expect(toggleAutopilot(off, "claude", "claude-opus-5-5")).toEqual([
      { harness: "claude", model: "claude-opus-5-5", note: "hard problems", disabled: false },
    ]);
  });

  test("toggling an unsaved model adds it, and a default model has no model id", () => {
    expect(toggleAutopilot([], "codex", "gpt-x")).toEqual([{ harness: "codex", model: "gpt-x" }]);
    expect(toggleAutopilot([], "claude", "")).toEqual([{ harness: "claude", model: "" }]);
  });

  test("a note is written onto its entry, removed entries are gone for good", () => {
    const value: AutopilotModelView[] = [{ harness: "claude", model: "claude-haiku-5" }];
    expect(setAutopilotNote(value, "claude", "claude-haiku-5", "fast")).toEqual([
      { harness: "claude", model: "claude-haiku-5", note: "fast" },
    ]);
    expect(removeAutopilot(value, "claude", "claude-haiku-5")).toEqual([]);
  });

  test("entries are matched by model id, so a harness default is distinct from its smallest model", () => {
    const value: AutopilotModelView[] = [
      { harness: "claude", model: "" },
      { harness: "claude", model: "claude-haiku-5" },
    ];
    expect(rows(value)[0]).toBe("claude:+on");
    expect(toggleAutopilot(value, "claude", "").filter((m) => m.model === "")).toEqual([
      { harness: "claude", model: "", disabled: true },
    ]);
  });
});
