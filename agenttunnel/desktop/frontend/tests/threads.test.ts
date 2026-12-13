// The sidebar tree: subthreads and pipeline stages sit under the thread that
// started them. Run with: npm test (bun test tests, no extra dependencies).
import { expect, test } from "bun:test";
import { arrangeThreads, type ThreadRow } from "../src/lib/threads";

type T = { id: string; parentThreadId?: string; pipelineFrom?: string };

/** Each row as `id@depth`, with `*` marking a workflow. */
const shape = (rows: ThreadRow<T>[]) => rows.map((r) => `${r.id}@${r.depth}${r.workflow ? "*" : ""}`);

test("stages sit flat under the first stage of their pipeline", () => {
  const rows = arrangeThreads<T>([
    { id: "review", pipelineFrom: "build" },
    { id: "build", pipelineFrom: "plan" },
    { id: "plan" },
    { id: "other" },
  ]);
  expect(shape(rows)).toEqual(["plan@0*", "review@1", "build@1", "other@0"]);
  expect(rows[0].subthreads).toBe(2);
});

test("a subthread stays under the thread that started it, not the workflow", () => {
  const rows = arrangeThreads<T>([
    { id: "sub", parentThreadId: "build" },
    { id: "build", pipelineFrom: "plan" },
    { id: "plan" },
  ]);
  expect(shape(rows)).toEqual(["plan@0*", "build@1", "sub@2"]);
});

test("a stage whose earlier stage is not listed heads the chain it leads", () => {
  const rows = arrangeThreads<T>([
    { id: "review", pipelineFrom: "build" },
    { id: "build", pipelineFrom: "gone" },
  ]);
  expect(shape(rows)).toEqual(["build@0*", "review@1"]);
});

test("a thread with no stages is not a workflow", () => {
  expect(shape(arrangeThreads<T>([{ id: "plan" }]))).toEqual(["plan@0"]);
});

test("a pipeline cycle still lists every thread once", () => {
  const rows = arrangeThreads<T>([
    { id: "a", pipelineFrom: "b" },
    { id: "b", pipelineFrom: "a" },
  ]);
  expect(rows.map((r) => r.id).sort()).toEqual(["a", "b"]);
});
