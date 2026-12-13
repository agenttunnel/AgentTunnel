// A turn's "N files changed" summary counts the edits in its window of the live
// log. After a rewind, the log still holds the removed turns' edits, so the
// turn left on screen must not count them.
// Run with: npm test (bun test tests, no extra dependencies).
import { expect, test } from "bun:test";
import type { LiveLine } from "../src/lib/liveLog";

// liveLog loads prefs, which listens on window at import time. Only that hook is
// needed, so a stub stands in for the import and is removed right after, so no
// other test file sees a window. The stub carries no-op timers: files load
// concurrently, and the wails drag module polls window.setInterval when its
// import races this one — a timer-less window is a trap for it.
const g = globalThis as { window?: unknown };
const hadWindow = "window" in g;
const prevWindow = g.window;
g.window = {
  addEventListener() {},
  removeEventListener() {},
  setInterval: () => 0,
  clearInterval() {},
};
const { turnChanges } = await import("../src/lib/turnChanges");
if (hadWindow) g.window = prevWindow;
else delete g.window;

function edit(id: number, at: string, path: string, diff: string): LiveLine {
  return {
    id,
    agentId: "a1",
    kind: "tool",
    text: "",
    at,
    tool: { name: "edit", path, status: "done", diff } as LiveLine["tool"],
  } as LiveLine;
}

const ONE_LINE = "+new line";

test("a turn's summary counts only edits made at or after its prompt", () => {
  const lines = [
    edit(1, "2026-12-01T10:00:00Z", "before.go", ONE_LINE),
    edit(2, "2026-12-01T10:05:00Z", "turn.go", ONE_LINE),
  ];
  const got = turnChanges(lines, "2026-12-01T10:01:00Z");
  expect(got?.map((c) => c.path)).toEqual(["turn.go"]);
});

test("without a rewind point, every edit in the window counts", () => {
  const lines = [
    edit(1, "2026-12-01T10:02:00Z", "a.go", ONE_LINE),
    edit(2, "2026-12-01T10:09:00Z", "b.go", ONE_LINE),
  ];
  expect(turnChanges(lines, "2026-12-01T10:00:00Z")?.map((c) => c.path)).toEqual(["a.go", "b.go"]);
});

test("after a rewind, the turn left on screen drops the removed turns' edits", () => {
  // Turn 1 edits a.go; turn 2 (removed) edits b.go at 10:05, its prompt was at 10:04.
  const lines = [
    edit(1, "2026-12-01T10:00:30Z", "a.go", ONE_LINE),
    edit(2, "2026-12-01T10:05:00Z", "b.go", ONE_LINE),
  ];
  const got = turnChanges(lines, "2026-12-01T10:00:00Z", "2026-12-01T10:04:00Z");
  expect(got?.map((c) => c.path)).toEqual(["a.go"]);
});

test("a turn started after the rewind keeps all its own edits", () => {
  // The rewind point is 10:04. A new turn started at 10:20 edits c.go at 10:21:
  // its window starts after the cut, so the cut never applies to it.
  const lines = [
    edit(1, "2026-12-01T10:05:00Z", "b.go", ONE_LINE),
    edit(2, "2026-12-01T10:21:00Z", "c.go", ONE_LINE),
  ];
  const got = turnChanges(lines, "2026-12-01T10:20:00Z", "2026-12-01T10:04:00Z");
  expect(got?.map((c) => c.path)).toEqual(["c.go"]);
});

test("an unparsable start time has no summary", () => {
  expect(turnChanges([], "not a time")).toBeNull();
});
