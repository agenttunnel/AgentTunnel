// The schedules' pure half: what a cron expression means to the reader, and
// the presets a schedule starts from.
// Run with: npm test (bun test tests, no extra dependencies).
import { expect, test } from "bun:test";
import { CRON_PRESETS, cronSummary } from "../src/lib/workflow";

test("every preset has a label and a five-field cron expression", () => {
  expect(CRON_PRESETS.length).toBeGreaterThan(3);
  for (const p of CRON_PRESETS) {
    expect(p.value.trim().split(/\s+/)).toHaveLength(5);
    expect(p.label.length).toBeGreaterThan(0);
  }
});

test("a preset's summary is its own label", () => {
  expect(cronSummary("0 9 * * *")).toBe(CRON_PRESETS[0].label);
  expect(cronSummary("  0 9 * * *  ")).toBe(CRON_PRESETS[0].label);
});

test("daily shapes read with their time and weekdays", () => {
  expect(cronSummary("30 14 * * *")).toBe("daily at 14:30");
  expect(cronSummary("0 9 * * 1-5")).toBe("Weekdays at 9:00");
  expect(cronSummary("0 18 * * 5")).toBe("Fridays at 18:00");
});

test("hourly and minute cadences read without a time", () => {
  expect(cronSummary("0 * * * *")).toBe("Every hour");
  expect(cronSummary("*/15 * * * *")).toBe("every 15 minutes");
});

test("day-of-month and malformed shapes fall through honestly", () => {
  expect(cronSummary("0 9 1 * *")).toBe("daily at 09:00 on day 1 of the month");
  expect(cronSummary("0 9 * * 2")).toBe("daily at 09:00 on weekday 2");
  expect(cronSummary("six fields here now what")).toBe("cron: six fields here now what");
});
