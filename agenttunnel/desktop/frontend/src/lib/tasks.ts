/** One task on the thread's agreed plan, as thread.get and the event fold carry it. */
export type TaskItem = {
  name: string;
  title: string;
  status: string;
  /** Names of earlier tasks that must be done first. */
  dependsOn?: string[];
};

/**
 * What a task looks like to the user. `running` is the leads' own "doing";
 * a todo task is `waiting` while a dependency is unfinished, else `ready`.
 */
export type TaskState = "running" | "done" | "ready" | "waiting";

export function taskStates(tasks: readonly TaskItem[]): Map<string, TaskState> {
  const done = new Set(tasks.filter((t) => t.status === "done").map((t) => t.name));
  const out = new Map<string, TaskState>();
  for (const t of tasks) {
    if (t.status === "done") out.set(t.name, "done");
    else if (t.status === "doing") out.set(t.name, "running");
    else out.set(t.name, (t.dependsOn ?? []).every((d) => done.has(d)) ? "ready" : "waiting");
  }
  return out;
}

/** The dependencies a plan row names. Waiting on just the row above is what a
 * list already says, so a linear plan shows no "after" chips. */
export function shownDeps(tasks: readonly TaskItem[], i: number): string[] {
  const deps = tasks[i]?.dependsOn ?? [];
  return deps.length === 1 && deps[0] === tasks[i - 1]?.name ? [] : deps;
}
