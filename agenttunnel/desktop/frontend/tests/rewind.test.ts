// A rewind's notice names the safety ref whenever files were restored, and the
// checkpoint list maps each turn's user message to its snapshot.
// Run with: npm test (bun test tests, no extra dependencies).
import { expect, test } from "bun:test";
import { checkpointAnchors, rewindNotice } from "../src/lib/rewind";

test("each checkpoint is keyed by the user message that anchors its turn", () => {
  const anchors = checkpointAnchors([
    { id: "ck_1", turn: 1, anchorMessageId: "m1" },
    { id: "ck_2", turn: 2, anchorMessageId: "m4" },
  ]);
  expect(anchors.get("m4")).toBe("ck_2");
  expect(anchors.get("m2")).toBeUndefined();
});

test("a conversation-only rewind names the turn and no safety ref", () => {
  expect(rewindNotice({ ok: true, turn: 3 })).toBe("Rewound to turn 3.");
});

test("a rewind with files names the safety ref and the restored count", () => {
  const notice = rewindNotice({
    ok: true,
    turn: 2,
    safetyRef: "refs/agenttunnel/rewind-safety/t1/rw_ab",
    restoredFiles: { restored: ["a.go", "b.go"], deleted: null, truncated: false },
  });
  expect(notice).toBe(
    "Rewound to turn 2. 2 files restored. Files from before the rewind are kept at refs/agenttunnel/rewind-safety/t1/rw_ab.",
  );
});

test("a truncated restore report does not claim an exact count", () => {
  const notice = rewindNotice({
    ok: true,
    turn: 2,
    safetyRef: "refs/agenttunnel/rewind-safety/t1/rw_ab",
    restoredFiles: { restored: null, deleted: null, truncated: true },
  });
  expect(notice).toContain("Files restored.");
  expect(notice).toContain("refs/agenttunnel/rewind-safety/t1/rw_ab");
});

// The composer after a rewind: the prompt comes first, typed text is never lost,
// and images are not attached twice or past the per-turn cap.
import { mergeRestoredImages, mergeRestoredText } from "../src/lib/rewind";

test("restored text goes first, with typed text kept after a blank line", () => {
  expect(mergeRestoredText("Fix the bug", "")).toBe("Fix the bug");
  expect(mergeRestoredText("Fix the bug", "   ")).toBe("Fix the bug");
  expect(mergeRestoredText("Fix the bug", "and the test")).toBe("Fix the bug\n\nand the test");
  expect(mergeRestoredText("", "typed only")).toBe("typed only");
});

type Img = { name: string; ref?: { id: string } };

test("restored images come first and an image already attached is not repeated", () => {
  const restored: Img[] = [{ name: "a", ref: { id: "img_a" } }];
  const typed: Img[] = [{ name: "a-again", ref: { id: "img_a" } }, { name: "b", ref: { id: "img_b" } }];
  const { kept, dropped } = mergeRestoredImages(restored, typed, 8);
  expect(kept.map((i) => i.name)).toEqual(["a", "b"]);
  expect(dropped.map((i) => i.name)).toEqual(["a-again"]);
});

test("the merged image list stops at the limit, and the overflow is reported", () => {
  const restored: Img[] = [{ name: "r1", ref: { id: "r1" } }, { name: "r2", ref: { id: "r2" } }];
  const typed: Img[] = [{ name: "t1" }, { name: "t2" }];
  const { kept, dropped } = mergeRestoredImages(restored, typed, 3);
  expect(kept.map((i) => i.name)).toEqual(["r1", "r2", "t1"]);
  expect(dropped.map((i) => i.name)).toEqual(["t2"]);
});
