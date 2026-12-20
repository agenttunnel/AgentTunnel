// The schedule picker offers only what is running now, subthreads included —
// and only in the thread being scheduled's own project.
import { expect, test } from "bun:test";
import { scheduleCandidates, type ScheduleThread } from "../src/lib/schedule";

const thread = (over: Partial<ScheduleThread> & { id: string }): ScheduleThread => ({
  title: over.id,
  ...over,
});

test("only running threads and subthreads are candidates", () => {
  const threads = [
    thread({ id: "idle", projectId: "prj_1", runningAgents: 0 }),
    thread({ id: "busy", projectId: "prj_1", runningAgents: 2 }),
    thread({ id: "sub", projectId: "prj_1", parentThreadId: "busy", runningAgents: 1 }),
    thread({ id: "unset", projectId: "prj_1" }),
  ];
  expect(scheduleCandidates(threads, thread({ id: "self", projectId: "prj_1" })).map((t) => t.id)).toEqual(["busy", "sub"]);
});

test("the scheduled thread and archived threads are never candidates", () => {
  const threads = [
    thread({ id: "self", projectId: "prj_1", runningAgents: 1 }),
    thread({ id: "filed", projectId: "prj_1", runningAgents: 1, archived: true }),
    thread({ id: "live", projectId: "prj_1", runningAgents: 1 }),
  ];
  expect(scheduleCandidates(threads, thread({ id: "self", projectId: "prj_1" })).map((t) => t.id)).toEqual(["live"]);
});

test("only threads in the scheduled thread's project are candidates", () => {
  const threads = [
    thread({ id: "here", projectId: "prj_1", runningAgents: 1 }),
    thread({ id: "sub-here", projectId: "prj_1", parentThreadId: "here", runningAgents: 1 }),
    thread({ id: "afar", projectId: "prj_2", runningAgents: 3 }),
    thread({ id: "loose", runningAgents: 1 }),
  ];
  expect(scheduleCandidates(threads, thread({ id: "self", projectId: "prj_1" })).map((t) => t.id)).toEqual([
    "here",
    "sub-here",
  ]);
});

test("a General thread only waits on General threads", () => {
  const threads = [
    thread({ id: "home", general: true, runningAgents: 1 }),
    thread({ id: "away", projectId: "prj_1", runningAgents: 1 }),
  ];
  expect(scheduleCandidates(threads, thread({ id: "self", general: true })).map((t) => t.id)).toEqual(["home"]);
  // And the other way around: a project thread never sees the General one.
  expect(scheduleCandidates(threads, thread({ id: "self", projectId: "prj_1" })).map((t) => t.id)).toEqual(["away"]);
});

test("an unknown thread to schedule offers nothing, not everything", () => {
  const threads = [thread({ id: "busy", projectId: "prj_1", runningAgents: 1 })];
  expect(scheduleCandidates(threads, null)).toEqual([]);
  expect(scheduleCandidates(threads, undefined)).toEqual([]);
});
