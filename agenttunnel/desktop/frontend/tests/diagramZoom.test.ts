import { expect, test } from "bun:test";
import { clampScale, ZOOM_MAX, ZOOM_MIN, zoomBy } from "../src/lib/diagramZoom";

test("zoom steps are multiplicative and land on round percents", () => {
  expect(zoomBy(1, 1)).toBe(1.25);
  expect(zoomBy(1.25, 1)).toBe(1.5625);
  expect(zoomBy(1.5625, -1)).toBeCloseTo(1.25);
});

test("zoom clamps at both ends", () => {
  expect(zoomBy(ZOOM_MAX, 1)).toBe(ZOOM_MAX);
  expect(zoomBy(ZOOM_MIN, -1)).toBe(ZOOM_MIN);
  expect(clampScale(99)).toBe(ZOOM_MAX);
  expect(clampScale(0.0001)).toBe(ZOOM_MIN);
});

test("in and out return to where they started", () => {
  let s = 1;
  for (let i = 0; i < 6; i++) s = zoomBy(s, 1);
  for (let i = 0; i < 6; i++) s = zoomBy(s, -1);
  expect(s).toBeCloseTo(1);
});
