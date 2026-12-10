import type { ThreadState as BoardThreadState } from "../components/ThreadBoard";

function sameThreadState(a: BoardThreadState, b: BoardThreadState): boolean {
  if (a.dirty !== b.dirty || a.prKnown !== b.prKnown) return false;
  const p = a.pr;
  const q = b.pr;
  if (!p || !q) return p === q;
  return p.number === q.number && p.url === q.url && p.state === q.state && p.draft === q.draft && p.reviewDecision === q.reviewDecision;
}

/** Keeps the entries that did not change, so memoized board cards keep their props. */
export function mergeThreadStates(
  prev: Record<string, BoardThreadState>,
  next: Record<string, BoardThreadState>,
): Record<string, BoardThreadState> {
  const ids = Object.keys(next);
  let changed = ids.length !== Object.keys(prev).length;
  const out: Record<string, BoardThreadState> = {};
  for (const id of ids) {
    const old = prev[id];
    const cur = next[id];
    if (old && sameThreadState(old, cur)) {
      out[id] = old;
    } else {
      out[id] = cur;
      changed = true;
    }
  }
  return changed ? out : prev;
}

/** Structural equality for wire JSON: walks both values and stops at the first difference, allocating nothing. */
export function sameValue(a: unknown, b: unknown): boolean {
  if (a === b) return true;
  if (typeof a !== "object" || typeof b !== "object" || a === null || b === null) return false;
  if (Array.isArray(a)) {
    if (!Array.isArray(b) || a.length !== b.length) return false;
    for (let i = 0; i < a.length; i++) if (!sameValue(a[i], b[i])) return false;
    return true;
  }
  if (Array.isArray(b)) return false;
  const ra = a as Record<string, unknown>;
  const rb = b as Record<string, unknown>;
  const keys = Object.keys(ra);
  if (keys.length !== Object.keys(rb).length) return false;
  for (const k of keys) {
    if (!Object.prototype.hasOwnProperty.call(rb, k) || !sameValue(ra[k], rb[k])) return false;
  }
  return true;
}

/** Returns `prev` when `next` holds the same data, so state setters keep the old reference and skip the re-render. */
export function keepSame<T>(prev: T, next: T): T {
  return sameValue(prev, next) ? prev : next;
}
