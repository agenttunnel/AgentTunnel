// The design → plan → implement → review chain is read off thread summaries.
// Run with: npm test (bun test tests, no extra dependencies).
import { expect, test } from "bun:test";
import { modeOf, nextStages, pipelineOf, type PipelineThread } from "../src/lib/pipeline";

// thread.list order: newest first.
const threads: PipelineThread[] = [
  { id: "review2", mode: "review", pipelineFrom: "implement" },
  { id: "review1", mode: "review", pipelineFrom: "implement" },
  { id: "implement", mode: "implement", pipelineFrom: "plan" },
  { id: "plan", mode: "plan" },
  { id: "loner", mode: "implement" },
];

test("every stage of a pipeline sees the whole chain, newest review first", () => {
  for (const id of ["plan", "implement", "review2"]) {
    const p = pipelineOf(threads, id);
    expect([p.plan?.id, p.implement?.id, p.review?.id]).toEqual(["plan", "implement", "review2"]);
  }
  // An older review still leads back to its plan.
  expect(pipelineOf(threads, "review1").plan?.id).toBe("plan");
});

test("archived threads drop out of the forward chain", () => {
  const p = pipelineOf([{ ...threads[0], archived: true }, ...threads.slice(1)], "plan");
  expect(p.review?.id).toBe("review1");
});

test("a thread outside a pipeline is its own stage only", () => {
  expect(pipelineOf(threads, "loner")).toEqual({ implement: threads[4] });
});

test("a multi-designer thread is still the design stage", () => {
  expect(modeOf({ id: "x", designRuntime: {}, designers: 3 })).toBe("design");
  expect(pipelineOf([{ id: "d", mode: "design", designers: 3 }, { id: "p", mode: "plan", pipelineFrom: "d" }], "p").design?.id).toBe("d");
});

test("older daemons without mode derive it from the runtimes", () => {
  expect(modeOf({ id: "x", designRuntime: {} })).toBe("design");
  expect(modeOf({ id: "x", planRuntimes: [{}] })).toBe("plan");
  expect(modeOf({ id: "x", interview: true })).toBe("review");
  expect(modeOf({ id: "x" })).toBe("implement");
  expect(nextStages("design")).toEqual(["plan", "implement"]);
  expect(nextStages("plan")).toEqual(["implement"]);
  expect(nextStages("implement")).toEqual(["review"]);
  expect(nextStages("review")).toEqual([]);
});
