import { expect, test } from "bun:test";
import { HOME_ARTS, parseHomeArt, pixelCells } from "../src/lib/homeArt";

test("an unset or unknown style falls back to the first", () => {
  expect(parseHomeArt(null)).toBe(HOME_ARTS[0].id);
  expect(parseHomeArt("gone")).toBe(HOME_ARTS[0].id);
  expect(parseHomeArt("pixel")).toBe("pixel");
});

test("block letters cover the whole word without overlapping", () => {
  const cells = pixelCells();
  expect(new Set(cells.map((c) => `${c.x}.${c.y}`)).size).toBe(cells.length);
  expect(Math.max(...cells.map((c) => c.x))).toBe(64);
  expect(Math.max(...cells.map((c) => c.y))).toBe(4);
});
