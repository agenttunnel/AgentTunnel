// The Context center tab survives a reload and a deep link, like the other tabs.
// Run with: npm test (bun test tests, no extra dependencies).
import { expect, test } from "bun:test";
import { parseRoute, routePath } from "../src/lib/route";

test("a Context tab link parses to the context center tab", () => {
  expect(parseRoute("/threads/t1", "?tab=context")).toEqual({ kind: "thread", id: "t1", tab: "context" });
});

test("the Context center tab writes its own route", () => {
  expect(routePath(null, "t1", "context")).toBe("/threads/t1?tab=context");
});
