/**
 * Diagram zoom math, pure so it runs without a DOM. Zoom steps are
 * multiplicative so a step feels the same at every scale.
 */

export const ZOOM_MIN = 0.2;
export const ZOOM_MAX = 8;
const STEP = 1.25;

/** clampScale keeps a zoom inside the comfortable range. */
export function clampScale(scale: number): number {
  return Math.min(ZOOM_MAX, Math.max(ZOOM_MIN, scale));
}

/** zoomBy steps a scale up (dir 1) or down (dir -1), clamped. */
export function zoomBy(scale: number, dir: 1 | -1): number {
  return clampScale(scale * (dir > 0 ? STEP : 1 / STEP));
}
