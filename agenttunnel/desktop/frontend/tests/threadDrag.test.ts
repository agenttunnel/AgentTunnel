// Smoke for the thread-drag helpers: only drags that carry a thread row count.
import { expect, test } from "bun:test";
import { beginThreadDrag, droppedThreadId, endThreadDrag, isThreadDrag } from "../src/lib/threadDrag";

const MIME = "application/x-agenttunnel-thread";

/** A minimal DataTransfer: enough for the helpers' reads and writes. */
function transfer(data: Record<string, string> = {}) {
  const store = { ...data };
  return {
    types: Object.keys(store),
    effectAllowed: "none",
    setData(type: string, value: string) {
      store[type] = value;
      this.types = Object.keys(store);
    },
    getData(type: string) {
      return store[type] ?? "";
    },
  } as unknown as DataTransfer;
}

test("a drag of a thread row is recognised by its data type", () => {
  const dt = transfer();
  beginThreadDrag({ dataTransfer: dt }, "t1");
  expect(isThreadDrag({ dataTransfer: dt })).toBe(true);
  expect(dt.effectAllowed).toBe("move");
  endThreadDrag();
});

test("other drags are not thread drags", () => {
  expect(isThreadDrag({ dataTransfer: transfer({ "text/plain": "x" }) })).toBe(false);
  expect(isThreadDrag({ dataTransfer: null })).toBe(false);
  expect(droppedThreadId({ dataTransfer: transfer({ "text/plain": "x" }) })).toBe(null);
});

test("a drop reads the thread id from the data, or from the live drag", () => {
  // Another window's drag carries the id only in its data.
  expect(droppedThreadId({ dataTransfer: transfer({ [MIME]: "t9" }) })).toBe("t9");
  const dt = transfer();
  beginThreadDrag({ dataTransfer: dt }, "t2");
  expect(droppedThreadId({ dataTransfer: dt })).toBe("t2");
  endThreadDrag();
});
