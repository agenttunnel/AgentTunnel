// The babysitter-pair label resolves its ref by id or name, once, for every row.
import { expect, test } from "bun:test";
import { agentByRef, pairLabel, type TreeAgent } from "../src/lib/agentTree";

const roleNames = { babysitter: "Babysitter", executor: "Executor" };

const maker = (over: Partial<TreeAgent> & Pick<TreeAgent, "id">): TreeAgent => ({
  role: "executor",
  status: "running",
  ...over,
});

test("a babysitter watches its executor, resolved by name or by id", () => {
  const exec = maker({ id: "a1", name: "implementer", role: "executor" });
  const byName = maker({ id: "a2", role: "babysitter", babysit: "implementer" });
  const byId = maker({ id: "a3", role: "babysitter", babysit: "a1" });
  const byRef = agentByRef([exec, byName, byId]);
  expect(pairLabel(byName, byRef, roleNames)).toBe("watching implementer");
  expect(pairLabel(byId, byRef, roleNames)).toBe("watching implementer");
});

test("the paired executor is babysat by its babysitter", () => {
  const sitter = maker({ id: "a1", name: "watcher", role: "babysitter", babysit: "a2" });
  const exec = maker({ id: "a2", name: "implementer", role: "executor", babysit: "watcher" });
  const byRef = agentByRef([sitter, exec]);
  expect(pairLabel(exec, byRef, roleNames)).toBe("babysat by watcher");
  expect(pairLabel(sitter, byRef, roleNames)).toBe("watching implementer");
});

test("an unresolved ref shows the raw ref, and an unpaired agent shows nothing", () => {
  const lone = maker({ id: "a1", role: "babysitter", babysit: "ghost" });
  const plain = maker({ id: "a2", role: "executor" });
  const byRef = agentByRef([lone, plain]);
  expect(pairLabel(lone, byRef, roleNames)).toBe("watching ghost");
  expect(pairLabel(plain, byRef, roleNames)).toBe("");
});

test("an unnamed partner falls back to its role name", () => {
  const exec = maker({ id: "a1", role: "executor" });
  const sitter = maker({ id: "a2", role: "babysitter", babysit: "a1" });
  const byRef = agentByRef([exec, sitter]);
  expect(pairLabel(sitter, byRef, roleNames)).toBe("watching Executor");
});

test("an id ref wins over another agent's matching name", () => {
  const named = maker({ id: "a1", name: "x", role: "executor" });
  const byId = maker({ id: "x", name: "other", role: "executor" });
  const sitter = maker({ id: "a3", role: "babysitter", babysit: "x" });
  const byRef = agentByRef([named, sitter, byId]);
  expect(pairLabel(sitter, byRef, roleNames)).toBe("watching other");
});
