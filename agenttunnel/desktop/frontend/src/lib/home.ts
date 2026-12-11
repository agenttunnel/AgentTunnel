// What the Home page says about the environment, derived from the thread list
// the app already polls. Pure, so it is testable without React.

import type { ThreadSummary } from "./appTypes";
import { placeOf } from "./threads";
import { groupSuperThreads } from "../components/SuperView";

const DAY = 24 * 60 * 60 * 1000;

export type HomeInsights = {
  needsYou: ThreadSummary[];
  running: ThreadSummary[];
  unseen: ThreadSummary[];
  /** The newest threads that are not already listed above, most recent first. */
  recent: ThreadSummary[];
  /** Threads touched in the last seven days. */
  activeThisWeek: number;
  /** The project or General with the most threads touched this week. */
  busiest: { place: string; threads: number } | null;
  /** Threads nobody has touched in 30 days: candidates to archive. */
  dormant: number;
  /** Running threads that have gone quiet past their stale threshold. */
  stale: number;
};

function age(t: ThreadSummary, now: number): number {
  const at = t.updatedAt ? Date.parse(t.updatedAt) : NaN;
  return Number.isNaN(at) ? Infinity : now - at;
}

export function homeInsights(threads: ThreadSummary[], now: number, recentLimit = 6): HomeInsights {
  const g = groupSuperThreads(threads);
  const listed = new Set([...g.attention, ...g.running, ...g.unseen].map((t) => t.id));
  const perPlace = new Map<string, number>();
  let activeThisWeek = 0;
  let dormant = 0;
  let stale = 0;
  for (const t of threads) {
    if (t.archived) continue;
    const old = age(t, now);
    if (old <= 7 * DAY) {
      activeThisWeek++;
      const place = placeOf(t);
      if (place) perPlace.set(place, (perPlace.get(place) ?? 0) + 1);
    }
    if (old > 30 * DAY && !(t.runningAgents ?? 0)) dormant++;
    if (t.stale && (t.runningAgents ?? 0) > 0) stale++;
  }
  let busiest: HomeInsights["busiest"] = null;
  for (const [place, count] of perPlace) {
    if (!busiest || count > busiest.threads) busiest = { place, threads: count };
  }
  return {
    needsYou: g.attention,
    running: g.running,
    unseen: g.unseen,
    recent: g.quiet.filter((t) => !t.draft && t.messages > 0 && !listed.has(t.id)).slice(0, recentLimit),
    activeThisWeek,
    busiest,
    dormant,
    stale,
  };
}

/** "Good morning" and friends, by the local hour. */
export function greeting(hour: number): string {
  if (hour < 5) return "Working late";
  if (hour < 12) return "Good morning";
  if (hour < 18) return "Good afternoon";
  return "Good evening";
}
