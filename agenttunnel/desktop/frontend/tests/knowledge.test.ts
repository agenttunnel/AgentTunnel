import { describe, expect, test } from "bun:test";
import { matchesQuery, type KnowledgeNode } from "../src/lib/knowledge";

const node = (title: string): KnowledgeNode => ({ id: "kn_1", kind: "finding", title, at: "" });

describe("matchesQuery", () => {
  test("an empty query matches every node", () => {
    expect(matchesQuery(node("Anything"), "  ")).toBe(true);
  });
  test("every word must appear, in any case and order", () => {
    expect(matchesQuery(node("Rate limit the login endpoint"), "LOGIN rate")).toBe(true);
    expect(matchesQuery(node("Rate limit the login endpoint"), "login sso")).toBe(false);
  });
  test("a card's summary is searched with its title", () => {
    const card = { ...node("Queue design"), summary: "One worker drains it in order" };
    expect(matchesQuery(card, "queue worker")).toBe(true);
  });
});
