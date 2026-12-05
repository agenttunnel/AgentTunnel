// The context composer's model: owners, groups, layout and the composed text.
// Run with: npm test (bun test tests, no extra dependencies).
import { expect, test } from "bun:test";
import {
  G,
  LEAD_OWNER,
  addCard,
  addGroup,
  composeText,
  deriveCards,
  deriveOwners,
  emptyCompose,
  groupHeight,
  layoutGraph,
  parseCompose,
  pruneCompose,
  removeCard,
  removeGroup,
} from "../src/lib/contextCompose";
import { foldThreadEvent } from "../src/lib/threadFold";
import type { ThreadState } from "../src/App";

const shared = { Goal: "ship it", Schema: "ids are ULIDs", result_impl: "done" };
const order = ["Goal", "Schema", "result_impl"];
const authors = { Goal: "", Schema: "agent-impl", result_impl: "agent-impl" };
const agents = [{ id: "agent-impl", name: "impl", role: "executor" }];

test("cards keep save order, and an unattributed card belongs to the orchestrator", () => {
  const cards = deriveCards(shared, order, authors);
  expect(cards.map((c) => c.title)).toEqual(order);
  expect(cards[0].ownerId).toBe(LEAD_OWNER);
  expect(cards[1].ownerId).toBe("agent-impl");
  // Older daemons send no authors at all.
  expect(deriveCards(shared, order, undefined).every((c) => c.ownerId === LEAD_OWNER)).toBe(true);
});

test("owners list the orchestrator first, then subagents by name", () => {
  // The subagent's card came first, yet the lead still leads.
  const cards = deriveCards(shared, ["Schema", "Goal"], authors);
  const owners = deriveOwners(cards, agents, { executor: "Executor" });
  expect(owners.map((o) => [o.name, o.lead])).toEqual([
    ["Orchestrator", true],
    ["impl", false],
  ]);
});

test("a card goes to the active group, or starts the first one", () => {
  let c = addCard(emptyCompose, "Goal");
  expect(c.groups).toEqual([{ id: "g1", name: "Group 1", cards: ["Goal"] }]);
  expect(c.active).toBe("g1");
  c = addCard(c, "Schema");
  c = addCard(c, "Schema"); // already there
  expect(c.groups[0].cards).toEqual(["Goal", "Schema"]);
  c = addGroup(c);
  c = addCard(c, "Goal"); // lands in the new, active group; the first keeps it
  expect(c.groups.map((g) => g.cards)).toEqual([["Goal", "Schema"], ["Goal"]]);
});

test("dropping on a named group ignores which group is active", () => {
  let c = addCard(addGroup(addGroup(emptyCompose)), "Goal", "g1");
  expect(c.groups.map((g) => g.cards)).toEqual([["Goal"], []]);
  expect(c.active).toBe("g1");
  c = addCard(c, "Schema", "gone"); // a group deleted mid-drag starts a fresh one
  expect(c.groups.at(-1)?.cards).toEqual(["Schema"]);
});

test("removing a group hands the active mark to the last one left", () => {
  let c = addGroup(addGroup(emptyCompose));
  c = removeGroup(c, "g2");
  expect(c.groups.map((g) => g.id)).toEqual(["g1"]);
  expect(c.active).toBe("g1");
  expect(removeGroup(c, "g1").active).toBeNull();
  expect(removeCard(addCard(emptyCompose, "Goal"), "g1", "Goal").groups[0].cards).toEqual([]);
});

test("a card that left the hub leaves its groups; nothing changes otherwise", () => {
  const c = addCard(addCard(emptyCompose, "Goal"), "Schema");
  expect(pruneCompose(c, new Set(["Goal", "Schema"]))).toBe(c);
  expect(pruneCompose(c, new Set(["Goal"])).groups[0].cards).toEqual(["Goal"]);
});

test("a group composes into one block naming each card's owner", () => {
  const cards = new Map(deriveCards(shared, order, authors).map((c) => [c.title, c]));
  const g = { id: "g1", name: "Brief", cards: ["Goal", "Schema", "missing"] };
  const text = composeText(g, cards, (id) => (id === LEAD_OWNER ? "Orchestrator" : "impl"));
  expect(text).toBe(
    "Context to use for this turn — Brief:\n\n### Goal (from Orchestrator)\nship it\n\n### Schema (from impl)\nids are ULIDs",
  );
  expect(composeText({ ...g, cards: [] }, cards, () => "")).toBe("");
});

test("a card and a block are capped so long cards cannot flood a prompt", () => {
  const titles = ["a", "b", "c", "d", "e", "f", "g", "h"];
  const cards = new Map(titles.map((t) => [t, { title: t, text: "x".repeat(5000), ownerId: LEAD_OWNER }]));
  const text = composeText({ id: "g1", name: "G", cards: titles }, cards, () => "O");
  // Each card is cut to 2000 characters, and the fifth is the last that fits 12000.
  expect(text).toContain(`${"x".repeat(2000)}…`);
  expect(text).not.toContain("x".repeat(2001));
  expect(text.match(/^### /gm)?.length).toBe(5);
  expect(text.length).toBeLessThan(12000 + 200);
});

test("the layout stacks cards by owner and centers each owner on its run", () => {
  const cards = deriveCards(shared, order, authors);
  const owners = deriveOwners(cards, agents, {});
  const g = { id: "g1", name: "G", cards: ["Schema"] };
  const l = layoutGraph(owners, cards, [g]);

  // The lead's one card, then the subagent's two.
  expect(l.cards.Goal.y).toBe(G.pad);
  expect(l.cards.Schema.y).toBe(G.pad + G.cardH + G.cardGap);
  expect(l.cards.result_impl.y).toBe(G.pad + 2 * (G.cardH + G.cardGap));
  const run = 2 * G.cardH + G.cardGap;
  expect(l.owners["agent-impl"].y).toBe(l.cards.Schema.y + (run - G.ownerH) / 2);

  // One owner edge per card, plus one per card in a group.
  expect(l.edges.filter((e) => !e.group)).toHaveLength(3);
  expect(l.edges.filter((e) => e.group === "g1")).toHaveLength(1);
  expect(l.groups.g1.h).toBe(groupHeight(1));
  expect(l.newGroup.y).toBe(G.pad + groupHeight(1) + G.groupGap);
  expect(l.height).toBeGreaterThan(l.newGroup.y + G.newGroupH);
});

test("an empty group still reserves a drop row", () => {
  expect(groupHeight(0)).toBe(groupHeight(1));
  expect(groupHeight(3)).toBe(groupHeight(1) + 2 * (G.chipH + G.chipGap));
});

test("saved groups load back, and anything unreadable is no groups", () => {
  const c = addCard(addCard(emptyCompose, "Goal"), "Schema");
  expect(parseCompose(JSON.stringify(c))).toEqual(c);
  expect(parseCompose(null)).toEqual(emptyCompose);
  expect(parseCompose("{nope")).toEqual(emptyCompose);
  const bad = parseCompose(JSON.stringify({ groups: [{ id: 1 }, { id: "g2", name: "N", cards: ["a", 3] }], active: "zzz" }));
  expect(bad).toEqual({ groups: [{ id: "g2", name: "N", cards: ["a"] }], active: "g2" });
});

test("a live context event keeps its owner, so a new card shows who saved it", () => {
  const base = { version: 4, shared: {}, sharedOrder: [], sharedAuthors: {} } as unknown as ThreadState;
  const ev = (seq: number, key: string, value: string, authorId: string) => ({
    seq,
    threadId: "t1",
    type: "context.shared-set",
    at: "2026-01-01T00:00:00Z",
    payload: { key, value, authorId },
  });
  let r = foldThreadEvent(base, ev(5, "Schema", "ids are ULIDs", "agent-impl"));
  if (r.kind !== "applied") throw new Error("not applied");
  r = foldThreadEvent(r.state, ev(6, "Schema", "ids are UUIDs", "agent-other"));
  if (r.kind !== "applied") throw new Error("not applied");
  const s = r.state as ThreadState & { sharedOrder: string[]; sharedAuthors: Record<string, string> };
  expect(s.sharedOrder).toEqual(["Schema"]);
  expect(s.shared).toEqual({ Schema: "ids are UUIDs" });
  expect(s.sharedAuthors).toEqual({ Schema: "agent-other" });
});

test("a removed card leaves the folded hub", () => {
  const base = {
    version: 1,
    shared: { Goal: "ship it", Schema: "ids are ULIDs" },
    sharedOrder: ["Goal", "Schema"],
    sharedAuthors: { Goal: "", Schema: "agent-impl" },
  } as unknown as ThreadState;
  const r = foldThreadEvent(base, {
    seq: 2,
    type: "context.shared-set",
    threadId: "t1",
    at: "2026-01-01T00:00:00Z",
    payload: { key: "Schema", value: "", authorId: "agent-impl", removed: true },
  });
  if (r.kind !== "applied") throw new Error("not applied");
  const s = r.state as ThreadState & { sharedOrder: string[]; sharedAuthors: Record<string, string> };
  expect(s.shared).toEqual({ Goal: "ship it" });
  expect(s.sharedOrder).toEqual(["Goal"]);
  expect(s.sharedAuthors).toEqual({ Goal: "" });
});
