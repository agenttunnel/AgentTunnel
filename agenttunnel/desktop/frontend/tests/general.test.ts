// General threads: no project and no worktree, filed under the General place.
// Run with: npm test (bun test tests, no extra dependencies).
import { expect, test } from "bun:test";
import { GENERAL_ID, GENERAL_PROJECT, createParams, placeOf } from "../src/lib/threads";
import { parseRoute, routePath } from "../src/lib/route";

test("a General thread lives in the General place, whatever its project field says", () => {
  expect(placeOf({ general: true })).toBe(GENERAL_ID);
  expect(placeOf({ general: true, projectId: "p1" })).toBe(GENERAL_ID);
});

test("a project thread lives in its project, and a threadless place is undefined", () => {
  expect(placeOf({ projectId: "p1" })).toBe("p1");
  expect(placeOf({ general: false, projectId: "p1" })).toBe("p1");
  expect(placeOf({})).toBeUndefined();
});

test("General creates with the general flag and never sends its place id", () => {
  expect(createParams(GENERAL_ID)).toEqual({ general: true });
  expect(createParams("p1")).toEqual({ projectId: "p1" });
  expect(JSON.stringify(createParams(GENERAL_ID))).not.toContain(GENERAL_ID);
});

test("General is named General and has the sentinel id", () => {
  expect(GENERAL_ID).toBe("@general");
  expect(GENERAL_PROJECT.name).toBe("General");
});

test("the General place round-trips through the /projects URL", () => {
  const path = routePath(GENERAL_ID, null);
  expect(path).toBe("/projects/%40general");
  expect(parseRoute(path)).toEqual({ kind: "project", id: GENERAL_ID });
  expect(parseRoute("/projects/@general")).toEqual({ kind: "project", id: GENERAL_ID });
});
