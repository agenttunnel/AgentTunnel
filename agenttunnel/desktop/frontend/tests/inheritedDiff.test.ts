// An inherited-context save sends only the files the user changed, so log lines
// agents appended meanwhile survive.
import { expect, test } from "bun:test";
import { inheritedDiff } from "../src/lib/inheritedDiff";

const base = { guide: "guide", log: "log", improvements: "ideas" };

test("a save sends only the fields that changed", () => {
  expect(inheritedDiff(base, { ...base, guide: "guide v2" })).toEqual({ guide: "guide v2" });
});

test("an unchanged save sends nothing", () => {
  expect(inheritedDiff(base, { ...base })).toBeNull();
});
