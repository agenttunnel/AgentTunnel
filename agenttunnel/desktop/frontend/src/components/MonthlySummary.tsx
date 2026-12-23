import { useCallback, useEffect, useState } from "react";
import { harnessName } from "../lib/limits";
import { currentMonthKey, monthLabel, type MonthlyStat } from "../lib/monthlyStats";
import type { Rpc } from "../lib/rpc";
import { fmtCost, fmtTokens, totalTokens } from "../lib/usage";

// The month only changes at midnight; re-checking hourly keeps the heading
// true without polling the rollup itself.
const CLOCK_MS = 3_600_000;

/**
 * MonthlySummary is the current month's local usage, one line per harness,
 * inside the sidebar's Usage popover next to the subscription limits meter.
 * It renders nothing until the month has usage, so the popover stays quiet
 * for a fresh environment. Only the current month is fetched toward the
 * client; older months live on the Stats page.
 */
export function MonthlySummary({ rpc }: { rpc: Rpc | null }) {
  const [stats, setStats] = useState<MonthlyStat[]>([]);
  const [now, setNow] = useState(() => Date.now());
  const month = currentMonthKey(new Date(now));

  const load = useCallback(() => {
    if (!rpc) return;
    rpc
      .call<MonthlyStat[]>("stats.monthly")
      .then((next) => setStats(next.filter((s) => s.month === month)))
      .catch(() => {
        /* keep the last reading; a failed load must not blank the popover */
      });
  }, [rpc, month]);

  useEffect(() => {
    load();
  }, [load]);

  useEffect(() => {
    const clock = window.setInterval(() => setNow(Date.now()), CLOCK_MS);
    return () => window.clearInterval(clock);
  }, []);

  if (stats.length === 0) return null;

  const totals = new Map<string, MonthlyStat["usage"]>();
  for (const s of stats) {
    const t = totals.get(s.harness) ?? { inputTokens: 0, outputTokens: 0, cachedTokens: 0, costUsd: 0, toolUses: 0 };
    t.inputTokens += s.usage.inputTokens;
    t.outputTokens += s.usage.outputTokens;
    t.cachedTokens += s.usage.cachedTokens;
    t.costUsd += s.usage.costUsd;
    t.toolUses += s.usage.toolUses;
    totals.set(s.harness, t);
  }
  const rows = [...totals.entries()].sort((a, b) => totalTokens(b[1]) - totalTokens(a[1]));

  return (
    <div className="monthly-summary">
      <div className="monthly-summary-head">
        {monthLabel(month)} usage
        <button type="button" className="limits-refresh" onClick={load} title="Refresh monthly usage">
          ↻
        </button>
      </div>
      {rows.map(([harness, u]) => (
        <div key={harness} className="monthly-summary-row">
          <span>{harnessName(harness)}</span>
          <span>
            {fmtTokens(totalTokens(u))} tokens · {fmtCost(u.costUsd)}
          </span>
        </div>
      ))}
    </div>
  );
}
