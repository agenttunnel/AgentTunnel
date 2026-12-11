// A folded turn's row: the answer's opening line, the hidden message count, and
// the turn's duration, so a long thread reads as a list of outcomes.
// Run with: npm test (bun test tests, no extra dependencies).
import { expect, test } from "bun:test";
import { foldSummary } from "../src/lib/turnFold";

const at = (s: number) => new Date(Date.UTC(2026, 0, 1, 0, 0, s)).toISOString();

test("the preview is the last answer's first line without markdown marks", () => {
  const s = foldSummary(at(0), [
    { author: "orchestrator", text: "Looking at it.", at: at(5) },
    { author: "status", text: "tests ran", at: at(30) },
    { author: "orchestrator", text: "\n## **Fixed** the `peer` mailbox\n\nDetails below.", at: at(130) },
  ]);
  expect(s.preview).toBe("Fixed the peer mailbox");
  expect(s.count).toBe(3);
  expect(s.duration).toBe("2m 10s");
});

test("a turn with no answer previews its last message", () => {
  const s = foldSummary(at(0), [{ author: "shell", text: "$ go test\nok", at: at(2) }]);
  expect(s.preview).toBe("$ go test");
  expect(s.duration).toBe("2.0s");
});

test("an empty response and a bad timestamp give no preview and no duration", () => {
  expect(foldSummary(at(0), [])).toEqual({ preview: "", count: 0, duration: "" });
  expect(foldSummary("not a date", [{ author: "solo", text: "done", at: at(1) }]).duration).toBe("");
});

test("a line that opens a code fence is never the preview", () => {
  const s = foldSummary(at(0), [{ author: "plan", text: "```\ncode\n```\nThe plan is ready", at: at(3) }]);
  expect(s.preview).toBe("code");
});
