// Inherited-context history: a save undoes only the files it changed, and a rule
// change reverts to the body it had, or removes a rule that did not exist.
import { expect, test } from "bun:test";
import { inheritedDiff, inheritedRuleEntry, inheritedSaveEntry } from "../src/lib/inheritedHistory";

const base = { guide: "guide", log: "log", improvements: "ideas" };

test("a save diffs only the fields that changed", () => {
  const { from, to, changed } = inheritedDiff(base, { ...base, guide: "guide v2" });
  expect(changed).toBe(true);
  expect(from).toEqual({ guide: "guide" });
  expect(to).toEqual({ guide: "guide v2" });
});

test("an unchanged save is not a change", () => {
  expect(inheritedDiff(base, { ...base }).changed).toBe(false);
});

test("undo sends the old values of the changed fields only, so appended log lines survive", async () => {
  const sent: [string, object][] = [];
  const call = async (method: string, params: object) => {
    sent.push([method, params]);
  };
  const { from, to } = inheritedDiff(base, { ...base, improvements: "ideas v2" });
  const entry = inheritedSaveEntry(call, from, to);
  expect(entry.label).toBe("edit improvements");
  await entry.undo();
  await entry.redo();
  expect(sent).toEqual([
    ["context.inherited.save", { improvements: "ideas" }],
    ["context.inherited.save", { improvements: "ideas v2" }],
  ]);
});

test("rule changes revert to the previous body, or remove a rule that was added", async () => {
  const sent: [string, object][] = [];
  const call = async (method: string, params: object) => {
    sent.push([method, params]);
  };

  const edit = inheritedRuleEntry(call, "style", "old", "new");
  expect(edit.label).toBe("edit rule style");
  await edit.undo();

  const add = inheritedRuleEntry(call, "style", null, "new");
  expect(add.label).toBe("add rule style");
  await add.undo();

  const remove = inheritedRuleEntry(call, "style", "old", null);
  expect(remove.label).toBe("delete rule style");
  await remove.undo();

  expect(sent).toEqual([
    ["context.inherited.rule.save", { name: "style", body: "old" }],
    ["context.inherited.rule.delete", { name: "style" }],
    ["context.inherited.rule.save", { name: "style", body: "old" }],
  ]);
});
