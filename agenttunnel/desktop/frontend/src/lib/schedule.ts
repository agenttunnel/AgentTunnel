// The schedule picker's candidates: the threads a schedule may wait on. Pure: no React.

/** The thread fields the schedule picker reads. */
export type ScheduleThread = {
  id: string;
  title: string;
  archived?: boolean;
  parentThreadId?: string;
  runningAgents?: number;
};

/**
 * Only what is running now can be waited on, subthreads included: a finished or
 * idle thread would not finish again, and an archived one is filed away. The
 * thread being scheduled never waits on itself.
 */
export function scheduleCandidates<T extends ScheduleThread>(
  threads: readonly T[],
  activeId: string | null | undefined,
): T[] {
  return threads.filter((t) => t.id !== activeId && !t.archived && (t.runningAgents ?? 0) > 0);
}
