// The sidebar's group sections: ungrouped first, named groups in the order the
// daemon's recency puts them, and a subthread kept under its top-level thread.
import { expect, test } from "bun:test";
import { clusterRows, type ThreadRow } from "../src/lib/threads";

const row = (id: string, depth: number, group?: string): ThreadRow<{ id: string; group?: string }> => ({
  id,
  group,
  depth,
  subthreads: 0,
});

test("without any group the list is one ungrouped section, order unchanged", () => {
  const sections = clusterRows([row("a", 0), row("b", 0), row("b1", 1)]);
  expect(sections).toEqual([{ group: "", rows: [row("a", 0), row("b", 0), row("b1", 1)] }]);
});

test("ungrouped threads come first, then groups in first-appearance order", () => {
  const sections = clusterRows([
    row("a", 0, "Auth"),
    row("b", 0),
    row("c", 0, "Billing"),
    row("d", 0, "Auth"),
    row("e", 0),
  ]);
  expect(sections.map((s) => s.group)).toEqual(["", "Auth", "Billing"]);
  expect(sections[0].rows.map((r) => r.id)).toEqual(["b", "e"]);
  expect(sections[1].rows.map((r) => r.id)).toEqual(["a", "d"]);
  expect(sections[2].rows.map((r) => r.id)).toEqual(["c"]);
});

test("a subthread stays with the top-level thread it sits under", () => {
  const sections = clusterRows([row("parent", 0, "Auth"), row("child", 1, "Billing"), row("other", 0)]);
  expect(sections.map((s) => s.group)).toEqual(["", "Auth"]);
  expect(sections[1].rows.map((r) => r.id)).toEqual(["parent", "child"]);
});
