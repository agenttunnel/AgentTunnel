// A sidebar row's age is short and relative, then falls back to a date.
import { expect, test } from "bun:test";
import { fmtAge } from "../src/components/ThreadClock";

const now = Date.parse("2026-12-05T12:00:00Z");
const ago = (ms: number) => new Date(now - ms).toISOString();

test("ages read as now, minutes, hours, days, then weeks", () => {
  expect(fmtAge(ago(20_000), now)).toBe("now");
  expect(fmtAge(ago(4 * 60_000), now)).toBe("4m");
  expect(fmtAge(ago(3 * 3_600_000), now)).toBe("3h");
  expect(fmtAge(ago(2 * 86_400_000), now)).toBe("2d");
  expect(fmtAge(ago(15 * 86_400_000), now)).toBe("2w");
});

test("a missing or bad time shows nothing", () => {
  expect(fmtAge(undefined, now)).toBe("");
  expect(fmtAge("nope", now)).toBe("");
});
