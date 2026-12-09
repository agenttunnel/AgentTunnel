// The Tasks board shows the plan and the dispatched agents as one set of cards.
import { expect, test } from "bun:test";
import { groupBoard, type BoardAgent } from "../src/lib/board";
import type { TaskItem } from "../src/lib/tasks";

const agent = (over: Partial<BoardAgent> & { id: string }): BoardAgent => ({
  role: "executor",
  task: "",
  status: "pending",
  ...over,
});

const plan: TaskItem[] = [
  { name: "api", title: "Build the API", status: "todo" },
  { name: "ui", title: "Build the UI", status: "todo", dependsOn: ["api"] },
  { name: "docs", title: "Write docs", status: "done" },
];

test("plan tasks with no agent show on the board in their status column", () => {
  const cols = groupBoard([], plan);
  expect(cols.todo.map((c) => c.name)).toEqual(["api", "ui"]);
  expect(cols.done.map((c) => c.name)).toEqual(["docs"]);
  expect(cols.todo[0].agent).toBeNull();
});

test("a plan task and the agent dispatched under its name are one card", () => {
  const cols = groupBoard(
    [agent({ id: "a1", name: "api", task: "full brief", status: "running" })],
    plan,
  );
  const all = [...cols.todo, ...cols.doing, ...cols.done, ...cols.failed];
  expect(all.filter((c) => c.name === "api")).toHaveLength(1);
  expect(cols.doing.map((c) => c.name)).toEqual(["api"]);
  expect(cols.doing[0].agent?.id).toBe("a1");
  expect(cols.doing[0].title).toBe("Build the API");
});

test("an agent with no plan task keeps its own card", () => {
  const cols = groupBoard([agent({ id: "a2", name: "lint", task: "run lint", status: "succeeded" })], []);
  expect(cols.done).toEqual([
    expect.objectContaining({ key: "a2", name: "lint", title: "run lint", column: "done" }),
  ]);
});

test("a pending agent does not hide a plan status the lead already set", () => {
  const cols = groupBoard([agent({ id: "a3", name: "docs", status: "pending" })], plan);
  expect(cols.done.map((c) => c.name)).toEqual(["docs"]);
});

test("a failed agent moves its linked plan task to failed", () => {
  const cols = groupBoard([agent({ id: "a4", name: "ui", status: "failed" })], plan);
  expect(cols.failed.map((c) => c.name)).toEqual(["ui"]);
});

test("team leads are never cards", () => {
  const cols = groupBoard([agent({ id: "lead", role: "orchestrator", status: "running" })], []);
  expect(Object.values(cols).flat()).toEqual([]);
});
