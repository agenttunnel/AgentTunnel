import { useMemo } from "react";
import { type BoardCard, BOARD_COLUMNS, type BoardColumnId, type BoardAgent } from "../lib/board";
import { agentName, agentPhase, askingAgents, resolveDeps, type AgentPhase } from "../lib/agentTree";
import type { AgentQuestion } from "../lib/questions";
import { PhaseGlyph } from "./AgentStatus";

/**
 * The thread's plan and dispatched work as a board. A to-do card names what it
 * waits on and whether that is blocking it (✓ for a dependency already done),
 * so a dependency chain reads at a glance. Cards with an agent open it; plan
 * work nobody has dispatched yet is shown but has nothing to open.
 */
export function KanbanBoard({
  agents,
  columns,
  roleNames,
  questions,
  onOpenAgent,
}: {
  agents: BoardAgent[];
  columns: Record<BoardColumnId, BoardCard[]>;
  roleNames: Record<string, string>;
  questions?: AgentQuestion[] | null;
  onOpenAgent: (id: string) => void;
}) {
  const asking = useMemo(() => askingAgents(questions), [questions]);
  const doneNames = useMemo(() => new Set(columns.done.map((c) => c.name)), [columns]);

  return (
    <div className="board" role="region" aria-label="Task board">
      {BOARD_COLUMNS.map((col) => {
        const cards = columns[col.id];
        return (
          <section key={col.id} className="board-col" aria-label={col.title}>
            <header className="board-col-head">
              <span>{col.title}</span>
              <span className="pill">{cards.length}</span>
            </header>
            <ul className="board-cards">
              {cards.map((c) => {
                const a = c.agent;
                let phase: AgentPhase;
                let deps: { label: string; ok: boolean }[];
                if (a) {
                  phase = agentPhase(a, agents, asking);
                  deps = resolveDeps(a, agents).map((d) => ({
                    label: agentName(d, roleNames),
                    ok: d.status === "succeeded",
                  }));
                } else {
                  deps = (c.task?.dependsOn ?? []).map((n) => ({ label: n, ok: doneNames.has(n) }));
                  if (c.column === "doing") phase = "running";
                  else if (c.column === "done") phase = "done";
                  else phase = deps.every((d) => d.ok) ? "queued" : "blocked";
                }
                const body = (
                  <>
                    <span className="board-card-top">
                      <PhaseGlyph phase={phase} />
                      <span className="board-card-name">{c.name}</span>
                      {a && <span className="board-card-role">{roleNames[a.role] || a.role}</span>}
                    </span>
                    <span className="board-card-task">{c.title}</span>
                    {deps.length > 0 && (
                      <span className="board-card-deps">
                        {phase === "blocked" ? "blocked by " : "after "}
                        {deps.map((d, i) => (
                          <span key={`${i}:${d.label}`} className={d.ok ? "dep-ok" : "dep-wait"}>
                            {i > 0 && ", "}
                            {d.label}
                            {d.ok ? " ✓" : ""}
                          </span>
                        ))}
                      </span>
                    )}
                  </>
                );
                const cls = `board-card${phase === "blocked" ? " blocked" : ""}`;
                return (
                  <li key={c.key}>
                    {a ? (
                      <button type="button" className={cls} onClick={() => onOpenAgent(a.id)}>
                        {body}
                      </button>
                    ) : (
                      <div className={`${cls} plan-only`}>{body}</div>
                    )}
                  </li>
                );
              })}
            </ul>
          </section>
        );
      })}
    </div>
  );
}
