import type { Rpc } from "./rpc";
import { useStatsRpc } from "./rpcStats";
import type { TokenUsage } from "./usage";

/** One month's usage on one harness and model across every thread in scope (stats.monthly). Month is local "YYYY-MM". */
export type MonthlyStat = {
  month: string;
  harness: string;
  model: string;
  usage: TokenUsage;
  threads: number;
  events: number;
};

const NONE: MonthlyStat[] = [];

/** The monthly usage rollup, loaded once and again only on refresh. */
export function useMonthlyStats(rpc: Rpc | null) {
  const { data, loading, error, refresh } = useStatsRpc<MonthlyStat[]>(rpc, "stats.monthly", NONE);
  return { stats: data, loading, error, refresh };
}

/** The current local month's key, e.g. "2026-12". */
export function currentMonthKey(now = new Date()): string {
  return `${now.getFullYear()}-${String(now.getMonth() + 1).padStart(2, "0")}`;
}

/** "2026-12" as "Dec 2026". */
export function monthLabel(month: string): string {
  const [y, m] = month.split("-").map(Number);
  if (!y || !m) return month;
  return new Date(y, m - 1, 1).toLocaleDateString(undefined, { month: "short", year: "numeric" });
}
