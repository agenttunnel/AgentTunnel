// The schedule picker offers only what is running now, subthreads included.
import { expect, test } from "bun:test";
import { scheduleCandidates, type ScheduleThread } from "../src/lib/schedule";

const thread = (over: Partial<ScheduleThread> & { id: string }): ScheduleThread => ({
  title: over.id,
  ...over,
});

test("only running threads and subthreads are candidates", () => {
  const threads = [
    thread({ id: "idle", runningAgents: 0 }),
    thread({ id: "busy", runningAgents: 2 }),
    thread({ id: "sub", parentThreadId: "busy", runningAgents: 1 }),
    thread({ id: "unset" }),
  ];
  expect(scheduleCandidates(threads, "self").map((t) => t.id)).toEqual(["busy", "sub"]);
});

test("the scheduled thread and archived threads are never candidates", () => {
  const threads = [
    thread({ id: "self", runningAgents: 1 }),
    thread({ id: "filed", runningAgents: 1, archived: true }),
    thread({ id: "live", runningAgents: 1 }),
  ];
  expect(scheduleCandidates(threads, "self").map((t) => t.id)).toEqual(["live"]);
});
