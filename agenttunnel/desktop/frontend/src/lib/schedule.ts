// The schedule picker's candidates: the threads a schedule may wait on. Pure: no React.
import { placeOf } from "./threads";

/** The thread fields the schedule picker reads. */
export type ScheduleThread = {
  id: string;
  title: string;
  archived?: boolean;
  parentThreadId?: string;
  runningAgents?: number;
  projectId?: string;
  general?: boolean;
};

/**
 * Only what is running now can be waited on, subthreads included: a finished or
 * idle thread would not finish again, and an archived one is filed away. And
 * only in the thread being scheduled's own project (General beside General):
 * the schedule's results hand work to the same checkout, never across
 * projects, and the daemon refuses anything else. The thread being scheduled
 * never waits on itself; an unknown one cannot be scheduled yet, so it offers
 * nothing rather than everything.
 */
export function scheduleCandidates<T extends ScheduleThread>(
  threads: readonly T[],
  active: ScheduleThread | null | undefined,
): T[] {
  if (!active) return [];
  const place = placeOf(active);
  return threads.filter(
    (t) => t.id !== active.id && !t.archived && placeOf(t) === place && (t.runningAgents ?? 0) > 0,
  );
}
