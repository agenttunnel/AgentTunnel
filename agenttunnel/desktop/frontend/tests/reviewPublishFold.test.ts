// The live fold records a published finding, so its button turns into the
// comment link without refetching the thread.
// Run with: npm test (bun test tests, no extra dependencies).
import { expect, test } from "bun:test";
import { foldThreadEvent } from "../src/lib/threadFold";

type State = Parameters<typeof foldThreadEvent>[0];

test("published findings accumulate on the thread", () => {
  const first = { key: "a.go:1:x", url: "https://github.com/o/r/pull/1#discussion_r1" };
  const second = { key: ":0:y", url: "https://github.com/o/r/pull/1#issuecomment-2" };
  let state = { version: 0 } as unknown as State;
  [first, second].forEach((payload, i) => {
    const res = foldThreadEvent(state, {
      seq: i + 1,
      threadId: "t1",
      type: "review.finding-published",
      at: "2026-12-12T10:00:00Z",
      payload,
    });
    expect(res.kind).toBe("applied");
    if (res.kind === "applied") state = res.state;
  });
  expect(state.reviewPublished).toEqual([first, second]);
});
