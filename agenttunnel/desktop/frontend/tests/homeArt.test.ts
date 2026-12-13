import { expect, test } from "bun:test";
import { HOME_ARTS, pickHomeArt, pixelCells } from "../src/lib/homeArt";

test("there are ten styles and a load never repeats the previous one", () => {
  expect(HOME_ARTS.length).toBe(10);
  for (const { id } of HOME_ARTS) {
    const seen = HOME_ARTS.map((_, i) => pickHomeArt(id, () => i / HOME_ARTS.length).id);
    expect(seen).not.toContain(id);
    expect(new Set(seen).size).toBe(HOME_ARTS.length - 1);
  }
});

test("block letters cover the whole word without overlapping", () => {
  const cells = pixelCells();
  expect(new Set(cells.map((c) => `${c.x}.${c.y}`)).size).toBe(cells.length);
  expect(Math.max(...cells.map((c) => c.x))).toBe(64);
  expect(Math.max(...cells.map((c) => c.y))).toBe(4);
});
