import { memo, useMemo, useState } from "react";
import { taskStates, type TaskItem, type TaskState } from "../lib/tasks";

const STATE_LABELS: Record<TaskState, string> = {
  running: "In progress",
  done: "Done",
  ready: "Ready",
  waiting: "Waiting on a dependency",
};

/**
 * The thread's plan, docked above the composer. The leads and solo agents
 * write it before they start and move each task as work goes: the glyph
 * colors say where a task stands, the "after" chips say what it waits on, and
 * the collapsed bar still names what is running. Only a running task animates.
 */
export const TaskDock = memo(function TaskDock({ tasks }: { tasks: TaskItem[] | null | undefined }) {
  const [open, setOpen] = useState(true);
  const states = useMemo(() => taskStates(tasks ?? []), [tasks]);
  if (!tasks || tasks.length === 0) return null;

  const done = tasks.filter((t) => states.get(t.name) === "done").length;
  const running = tasks.filter((t) => states.get(t.name) === "running");
  const label = running[0]?.title ?? (done === tasks.length ? "All done" : "");

  return (
    <section className={`task-dock${open ? " open" : ""}`} aria-label="Plan">
      <button
        type="button"
        className="task-dock-head"
        aria-expanded={open}
        onClick={() => setOpen((o) => !o)}
        title={open ? "Collapse the plan" : "Expand the plan"}
      >
        <span className="task-dock-chev" aria-hidden="true">
          ›
        </span>
        <span className="task-dock-tag">Plan</span>
        <span className="pill">
          {done}/{tasks.length}
        </span>
        <span className="task-dock-bar" aria-hidden="true">
          <span className="task-dock-fill" style={{ transform: `scaleX(${done / tasks.length})` }} />
        </span>
        <span className={`task-dock-now${running.length > 0 ? " running" : ""}`}>
          {running.length > 1 ? `${running.length} running · ` : ""}
          {label}
        </span>
      </button>
      {open && (
        <ol className="task-dock-rows">
          {tasks.map((t) => {
            const state = states.get(t.name) ?? "ready";
            return (
              <li key={t.name} className={`task-dock-row ${state}`}>
                <span className="task-dock-glyph" role="img" aria-label={STATE_LABELS[state]} title={STATE_LABELS[state]} />
                <span className="task-dock-title" title={t.title}>
                  {t.title}
                </span>
                {t.dependsOn && t.dependsOn.length > 0 && (
                  <span className="task-dock-deps">
                    <span className="task-dock-after">after</span>
                    {t.dependsOn.map((d) => (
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
