import { useMemo, useState } from "react";
import { harnessName } from "../lib/limits";
import { currentMonthKey, monthLabel, type MonthlyStat } from "../lib/monthlyStats";
import { addUsage, fmtCost, fmtTokens, totalTokens, type TokenUsage } from "../lib/usage";

type Metric = "tokens" | "cost";

/**
 * MonthlyUsagePanel tracks token spend month by month: one row per harness and
 * model inside a month, a total under each month, and the current month first.
 * Bars are scaled to the busiest month by the chosen metric, so the shape of
 * the year reads at a glance. Command Code and Codex report no dollar cost, so
 * their cost column stays $0.0000; tokens are the honest measure there.
 */
export function MonthlyUsagePanel({
  stats,
  loading,
  error,
  onRefresh,
}: {
  stats: MonthlyStat[];
  loading: boolean;
  error: string | null;
  onRefresh: () => void;
}) {
  const [metric, setMetric] = useState<Metric>("tokens");
  const valueOf = (u: TokenUsage) => (metric === "tokens" ? totalTokens(u) : u.costUsd);

  // Group rows under their month, current month first, then newest to oldest.
  const groups = useMemo(() => {
    const byMonth = new Map<string, { month: string; rows: MonthlyStat[]; total: TokenUsage }>();
    for (const s of stats) {
      let g = byMonth.get(s.month);
      if (!g) {
        g = { month: s.month, rows: [], total: { inputTokens: 0, outputTokens: 0, cachedTokens: 0, costUsd: 0, toolUses: 0 } };
        byMonth.set(s.month, g);
      }
      g.rows.push(s);
      g.total = addUsage(g.total, s.usage);
    }
    const now = currentMonthKey();
    return [...byMonth.values()]
      .map((g) => {
        g.rows.sort((a, b) =>
          a.harness === b.harness ? a.model.localeCompare(b.model) : a.harness.localeCompare(b.harness),
        );
        return g;
      })
      .sort((a, b) => {
        if (a.month === now) return -1;
        if (b.month === now) return 1;
        return b.month.localeCompare(a.month);
      });
  }, [stats]);

  const busiest = Math.max(1, ...groups.map((g) => valueOf(g.total)));
  const shown = metric === "tokens" ? (u: TokenUsage) => fmtTokens(totalTokens(u)) : (u: TokenUsage) => fmtCost(u.costUsd);

  return (
    <div className="stats-panel">
      <div className="panel-bar">
        <span className="chat-title">Monthly usage</span>
        <button onClick={onRefresh} disabled={loading}>
          {loading ? "Loading…" : "Refresh"}
        </button>
      </div>
      <div className="stats-scope" role="tablist" aria-label="Monthly usage metric">
        {(["tokens", "cost"] as const).map((m) => (
          <button
            key={m}
            role="tab"
            title={m === "tokens" ? "Input plus output tokens" : "Reported dollar cost (Command Code and Codex report none)"}
            aria-selected={metric === m}
            className={metric === m ? "on" : ""}
            onClick={() => setMetric(m)}
          >
            {m === "tokens" ? "Tokens" : "Cost"}
          </button>
        ))}
      </div>
      {error && <p className="hint err-text">{error}</p>}
      {groups.length === 0 && !error && (
        <p className="hint">{loading ? "Loading…" : "No usage recorded yet."}</p>
      )}
      {groups.map((g) => (
        <div key={g.month} className="monthly-group">
          <div className="monthly-head">
            <span className="stats-name">
              {monthLabel(g.month)}
              {g.month === currentMonthKey() ? " · current" : ""}
            </span>
            <span className="monthly-total">
              {shown(g.total)}
              {metric === "tokens" ? ` · ${fmtCost(g.total.costUsd)}` : ""}
            </span>
          </div>
          <div className="stats-bar" style={{ width: `${(valueOf(g.total) / busiest) * 100}%` }} />
          <table className="stats-table">
            <thead>
              <tr>
                <th>Harness</th>
                <th>Model</th>
                <th className="num">Threads</th>
                <th className="num">Tokens</th>
                <th className="num">Cost</th>
                <th className="num">Tools</th>
              </tr>
            </thead>
            <tbody>
              {g.rows.map((s) => (
                <tr key={`${s.harness}/${s.model}`}>
                  <td>{harnessName(s.harness)}</td>
                  <td title={s.model || "harness default"}>{s.model || "default"}</td>
                  <td className="num">{s.threads}</td>
                  <td className="num" title={`in ${fmtTokens(s.usage.inputTokens)} · out ${fmtTokens(s.usage.outputTokens)} · cached ${fmtTokens(s.usage.cachedTokens)}`}>
                    {fmtTokens(totalTokens(s.usage))}
                  </td>
                  <td className="num">{fmtCost(s.usage.costUsd)}</td>
                  <td className="num">{s.usage.toolUses}</td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      ))}
    </div>
  );
}
