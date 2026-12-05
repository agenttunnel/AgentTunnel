// The plan dock's task states come from status and dependencies alone.
import { expect, test } from "bun:test";
import { shownDeps, taskStates, type TaskItem } from "../src/lib/tasks";

const plan: TaskItem[] = [
  { name: "api", title: "API", status: "done" },
  { name: "db", title: "Schema", status: "doing" },
  { name: "ui", title: "UI", status: "todo", dependsOn: ["api"] },
  { name: "e2e", title: "E2E", status: "todo", dependsOn: ["ui", "db"] },
];

test("status and dependencies decide each task's state", () => {
  const s = taskStates(plan);
  expect(s.get("api")).toBe("done");
  expect(s.get("db")).toBe("running");
  expect(s.get("ui")).toBe("ready");
  expect(s.get("e2e")).toBe("waiting");
});

test("a task unblocks once every dependency is done", () => {
  const next = plan.map((t) => (t.name === "ui" || t.name === "db" ? { ...t, status: "done" } : t));
  expect(taskStates(next).get("e2e")).toBe("ready");
});

test("a running task stays running while a dependency is open", () => {
  const s = taskStates([
    { name: "a", title: "A", status: "todo" },
    { name: "b", title: "B", status: "doing", dependsOn: ["a"] },
  ]);
  expect(s.get("b")).toBe("running");
});

test("a row names its dependencies only when they are not just the row above", () => {
  const linear: TaskItem[] = [
    { name: "a", title: "A", status: "todo" },
    { name: "b", title: "B", status: "todo", dependsOn: ["a"] },
    { name: "c", title: "C", status: "todo", dependsOn: ["a"] },
    { name: "d", title: "D", status: "todo", dependsOn: ["c", "b"] },
  ];
  expect(shownDeps(linear, 0)).toEqual([]);
  expect(shownDeps(linear, 1)).toEqual([]);
  expect(shownDeps(linear, 2)).toEqual(["a"]);
  expect(shownDeps(linear, 3)).toEqual(["c", "b"]);
});
