import { memo, useMemo, useState } from "react";
import { shownDeps, taskStates, type TaskItem, type TaskState } from "../lib/tasks";
import { TurnStatus, type TurnState } from "./TurnActivity";

const STATE_LABELS: Record<TaskState, string> = {
  running: "In progress",
  done: "Done",
  ready: "Ready",
  waiting: "Waiting on a dependency",
};

/**
 * The running turn and the thread's plan, docked above the composer: one place
 * to watch. While a turn runs its status line heads the dock and the plan
 * toggle sits at its end; between turns the plan head stands alone. Glyph
 * colors say where a task stands, and an "after" chip shows only when a task
 * waits on something other than the row above it. Only a running task animates.
 */
export const TaskDock = memo(function TaskDock({
  tasks,
  turn,
  onToggleLog,
  onJumpToQuestion,
}: {
  tasks: TaskItem[] | null | undefined;
  turn: TurnState | null;
  onToggleLog: () => void;
  onJumpToQuestion: () => void;
}) {
  const [open, setOpen] = useState(true);
  const list = tasks ?? [];
  const states = useMemo(() => taskStates(list), [tasks]);
  if (list.length === 0 && !turn) return null;

  const done = list.filter((t) => states.get(t.name) === "done").length;
  const running = list.filter((t) => states.get(t.name) === "running");
  const label = running[0]?.title ?? (done === list.length ? "All done" : "");
  const plan = list.length > 0;
  const toggle = (
    <>
      <span className="task-dock-chev" aria-hidden="true">
        ›
      </span>
      <span className="task-dock-tag">Plan</span>
      <span className="pill">
        {done}/{list.length}
      </span>
      <span className="task-dock-bar" aria-hidden="true">
        <span className="task-dock-fill" style={{ transform: `scaleX(${done / list.length})` }} />
      </span>
    </>
  );

  return (
    <section
      className={`task-dock${open && plan ? " open" : ""}${turn ? " live" : ""}${turn && turn.waiting > 0 ? " waiting" : ""}`}
      aria-label={plan ? "Turn status and plan" : "Turn status"}
    >
      {turn ? (
        <div className="task-dock-live">
          <TurnStatus turn={turn} onToggleLog={onToggleLog} onJumpToQuestion={onJumpToQuestion} />
          {plan && (
            <button
              type="button"
              className="task-dock-plan"
              aria-expanded={open}
              onClick={() => setOpen((o) => !o)}
              title={open ? "Collapse the plan" : "Expand the plan"}
            >
              {toggle}
            </button>
          )}
        </div>
      ) : (
        <button
          type="button"
          className="task-dock-head"
          aria-expanded={open}
          onClick={() => setOpen((o) => !o)}
          title={open ? "Collapse the plan" : "Expand the plan"}
        >
          {toggle}
          <span className={`task-dock-now${running.length > 0 ? " running" : ""}`}>
            {running.length > 1 ? `${running.length} running · ` : ""}
            {label}
          </span>
        </button>
      )}
      {open && plan && (
        <ol className="task-dock-rows">
          {list.map((t, i) => {
            const state = states.get(t.name) ?? "ready";
            const deps = shownDeps(list, i);
            return (
              <li key={t.name} className={`task-dock-row ${state}`}>
                <span className="task-dock-glyph" role="img" aria-label={STATE_LABELS[state]} title={STATE_LABELS[state]} />
                <span className="task-dock-title" title={t.title}>
                  {t.title}
                </span>
                {deps.length > 0 && (
                  <span className="task-dock-deps">
                    <span className="task-dock-after">after</span>
                    {deps.map((d) => (
                      <span key={d} className={`task-dock-dep ${states.get(d) ?? "ready"}`}>
                        {d}
                      </span>
                    ))}
                  </span>
                )}
              </li>
            );
          })}
        </ol>
      )}
    </section>
  );
});
