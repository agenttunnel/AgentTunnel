// Undo/redo stacks: a new change ends the redo branch, and a deleted thread's entries leave both stacks.
import { expect, test } from "bun:test";
import { HISTORY_LIMIT, type HistoryEntry, forgetThread, pushEntry } from "../src/lib/historyStack";

const entry = (label: string, threadIds?: string[]): HistoryEntry => ({
  label,
  threadIds,
  undo: async () => {},
  redo: async () => {},
});
const empty = { undo: [], redo: [] };

test("a recorded change lands on the undo stack and clears redo", () => {
  const a = entry("a");
  const withRedo = { undo: [], redo: [entry("b")] };
  const next = pushEntry(withRedo, a);
  expect(next.undo).toEqual([a]);
  expect(next.redo).toEqual([]);
});

test("the oldest changes fall off past the limit", () => {
  let s = empty;
  for (let i = 0; i < HISTORY_LIMIT + 3; i++) s = pushEntry(s, entry(`e${i}`));
  expect(s.undo.length).toBe(HISTORY_LIMIT);
  expect(s.undo[0].label).toBe("e3");
});

test("deleting a thread drops its entries from both stacks and keeps the rest", () => {
  const keep = entry("other");
  const gone = entry("rename", ["t1"]);
  const shared = entry("archive two", ["t1", "t2"]);
  const redoGone = entry("schedule", ["t1"]);
  const s = forgetThread({ undo: [keep, gone, shared], redo: [redoGone] }, "t1");
  expect(s.undo).toEqual([keep]);
  expect(s.redo).toEqual([]);
});

test("an entry with no thread survives a thread delete", () => {
  const role = entry("role runtime");
  expect(forgetThread({ undo: [role], redo: [] }, "t1").undo).toEqual([role]);
});
