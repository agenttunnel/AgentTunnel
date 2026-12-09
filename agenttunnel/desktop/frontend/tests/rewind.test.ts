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
