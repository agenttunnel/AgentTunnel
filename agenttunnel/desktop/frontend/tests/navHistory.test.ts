// The desktop's Back/Forward stacks: pure place bookkeeping, the same rules
// an editor's undo uses for its redo branch.
// Run with: npm test (bun test tests, no extra dependencies).
import { describe, expect, test } from "bun:test";
import {
  EMPTY_STACKS,
  goBackPlace,
  goForwardPlace,
  NAV_LIMIT,
  pushPlace,
  samePlace,
  type NavPlace,
} from "../src/lib/navHistory";

const place = (over: Partial<NavPlace> = {}): NavPlace => ({
  page: "home",
  projectId: null,
  threadId: null,
  tab: "chat",
  ...over,
});

describe("pushPlace", () => {
  test("records the place left and starts empty", () => {
    const s = pushPlace(EMPTY_STACKS, place());
    expect(s).toEqual({ back: [place()], forward: [] });
  });

  test("a repeat of the top stop pushes nothing", () => {
    let s = pushPlace(EMPTY_STACKS, place({ threadId: "t1" }));
    s = pushPlace(s, place({ threadId: "t1" }));
    expect(s.back).toHaveLength(1);
  });

  test("leaving the place you returned to pushes nothing", () => {
    // Back planted t1 on top; leaving it again for somewhere new pushes the
    // new origin only when it differs from the top.
    let s = pushPlace(EMPTY_STACKS, place());
    s = pushPlace(s, place({ threadId: "t1" }));
    s = { back: s.back, forward: [place({ threadId: "t2" })] };
    s = pushPlace(s, place({ threadId: "t1" }));
    expect(s.back.map((p) => p.threadId)).toEqual([null, "t1"]);
    expect(s.forward).toEqual([]);
  });

  test("oldest stops fall off at the limit", () => {
    let s = EMPTY_STACKS;
    for (let i = 0; i <= NAV_LIMIT; i++) s = pushPlace(s, place({ threadId: `t${i}` }));
    expect(s.back).toHaveLength(NAV_LIMIT);
    expect(s.back[0].threadId).toBe("t1");
  });
});

describe("goBackPlace / goForwardPlace", () => {
  const t = (id: string | null) => place({ threadId: id });

  test("back parks the current place on forward, then forward returns it", () => {
    // Walk home → t1 → t2, recording each place as it is left.
    let s = pushPlace(EMPTY_STACKS, place());
    s = pushPlace(s, t("t1"));
    const back = goBackPlace(s, t("t2"));
    expect(back?.place).toEqual(t("t1"));
    expect(back?.stacks.back).toEqual([place()]);
    expect(back?.stacks.forward).toEqual([t("t2")]);
    const fwd = goForwardPlace(back!.stacks, t("t1"));
    expect(fwd?.place).toEqual(t("t2"));
    expect(fwd?.stacks.back.map((p) => p.threadId)).toEqual([null, "t1"]);
    expect(fwd?.stacks.forward).toEqual([]);
  });

  test("walking somewhere new after Back drops the forward branch", () => {
    let s = pushPlace(EMPTY_STACKS, place());
    s = pushPlace(s, t("t1"));
    const back = goBackPlace(s, t("t2"));
    // At t1 again; leaving it for somewhere new drops the parked t2.
    s = pushPlace(back!.stacks, t("t1"));
    expect(s.back.map((p) => p.threadId)).toEqual([null, "t1"]);
    expect(s.forward).toEqual([]);
  });

  test("both ends refuse on an empty stack", () => {
    expect(goBackPlace(EMPTY_STACKS, t("t1"))).toBeNull();
    expect(goForwardPlace(EMPTY_STACKS, t("t1"))).toBeNull();
  });
});

test("samePlace compares every field of a stop", () => {
  expect(samePlace(place(), place())).toBe(true);
  expect(samePlace(place(), place({ page: "threads" }))).toBe(false);
  expect(samePlace(place(), place({ projectId: "p1" }))).toBe(false);
  expect(samePlace(place(), place({ threadId: "t1" }))).toBe(false);
  expect(samePlace(place(), place({ tab: "review" }))).toBe(false);
});
