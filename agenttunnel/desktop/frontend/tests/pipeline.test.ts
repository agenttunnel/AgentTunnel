// The plan → build → review chain is read off thread summaries.
// Run with: npm test (bun test tests, no extra dependencies).
import { expect, test } from "bun:test";
import { nextStage, pipelineOf, stageOf, type PipelineThread } from "../src/lib/pipeline";

// thread.list order: newest first.
const threads: PipelineThread[] = [
  { id: "review2", stage: "review", pipelineFrom: "build" },
  { id: "review1", stage: "review", pipelineFrom: "build" },
  { id: "build", stage: "build", pipelineFrom: "plan" },
  { id: "plan", stage: "plan" },
  { id: "loner", stage: "build" },
];

test("every stage of a pipeline sees the whole chain, newest review first", () => {
  for (const id of ["plan", "build", "review2"]) {
    const p = pipelineOf(threads, id);
    expect([p.plan?.id, p.build?.id, p.review?.id]).toEqual(["plan", "build", "review2"]);
  }
  // An older review still leads back to its plan.
  expect(pipelineOf(threads, "review1").plan?.id).toBe("plan");
});

test("archived threads drop out of the forward chain", () => {
  const p = pipelineOf([{ ...threads[0], archived: true }, ...threads.slice(1)], "plan");
  expect(p.review?.id).toBe("review1");
});

test("a thread outside a pipeline is its own stage only", () => {
  expect(pipelineOf(threads, "loner")).toEqual({ build: threads[4] });
});

test("older daemons without stage derive it from the plan panel", () => {
  expect(stageOf({ id: "x", planRuntimes: [{}] })).toBe("plan");
  expect(stageOf({ id: "x" })).toBe("build");
  expect(nextStage("plan")).toBe("build");
  expect(nextStage("review")).toBeNull();
});
