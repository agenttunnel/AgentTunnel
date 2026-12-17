// Review requests: link parsing, request labels and numbers.
// Run with: npm test (bun test tests, no extra dependencies).
import { expect, test } from "bun:test";
import {
  allFailed,
  beginRun,
  clearFailures,
  endRun,
  failureText,
  groupByProject,
  parseReviewLinks,
  requestLabel,
  requestNumber,
  retrySetup,
  reviewRun,
  startReviews,
} from "../src/lib/reviewBatch";

test("links split on lines, spaces and commas, drop duplicates, and keep their order", () => {
  const text = [
    "https://github.com/o/r/pull/1",
    "https://github.com/o/r/pull/2, https://github.com/o/r/pull/1",
    "  https://gitlab.com/g/p/-/merge_requests/3\n",
  ].join("\n");
  expect(parseReviewLinks(text)).toEqual([
    "https://github.com/o/r/pull/1",
    "https://github.com/o/r/pull/2",
    "https://gitlab.com/g/p/-/merge_requests/3",
  ]);
  expect(parseReviewLinks("  \n , ")).toEqual([]);
});

test("spellings of one request count once, and the first spelling is kept", () => {
  const text = [
    "https://github.com/o/r/pull/1",
    "https://github.com/o/r/pull/1/",
    "https://github.com/o/r/pull/1/files",
    "https://github.com/o/r/pull/1?tab=files",
    "https://github.com/o/r/pull/1#discussion",
    "http://github.com/o/r/pull/1",
    "https://GitHub.com/o/r/pull/1",
    "https://github.com:443/o/r/pull/1",
    "https://github.com/o/r/pull/2",
  ].join("\n");
  expect(parseReviewLinks(text)).toEqual([
    "https://github.com/o/r/pull/1",
    "https://github.com/o/r/pull/2",
  ]);
  // A later spelling with a different path is a different request.
  expect(parseReviewLinks("https://github.com/o/r/pull/1\nhttps://github.com/o/r/pull/10")).toHaveLength(2);
});

test("request labels name the PR or MR number, or fall back to the branch", () => {
  expect(requestLabel("https://github.com/o/r/pull/7")).toBe("PR #7");
  expect(requestLabel("https://gitlab.com/g/p/-/merge_requests/12")).toBe("MR !12");
  expect(requestLabel("")).toBe("Branch");
});

test("request numbers match the label's number, and a branch has none", () => {
  expect(requestNumber("https://github.com/o/r/pull/7")).toBe(7);
  expect(requestNumber("https://gitlab.com/g/p/-/merge_requests/12")).toBe(12);
  expect(requestNumber("")).toBe(0);
});

const projects = [
  { id: "a", name: "A" },
  { id: "b", name: "B" },
];
const link = (projectId: string, n: number) => ({ projectId, url: `https://github.com/o/${projectId}/pull/${n}` });

test("groupByProject follows the projects' order, keeps pick order and drops unknown projects", () => {
  expect(groupByProject([link("b", 2), link("a", 5), link("gone", 1), link("b", 1)], projects)).toEqual([
    { projectId: "a", projectName: "A", urls: [link("a", 5).url] },
    { projectId: "b", projectName: "B", urls: [link("b", 2).url, link("b", 1).url] },
  ]);
});

/** A daemon that records its calls and refuses the ones `fails` picks. */
function fakeRpc(fails: (method: string, params: any) => boolean = () => false) {
  const calls: [string, any][] = [];
  let made = 0;
  return {
    calls,
    methods: (threadId: string) => calls.filter(([, p]) => p?.threadId === threadId).map(([m]) => m),
    async call<T>(method: string, params?: any): Promise<T> {
      calls.push([method, params]);
      if (fails(method, params)) throw new Error(`no ${method}`);
      return (method === "thread.create" ? { threadId: `t-${params.projectId}-${++made}` } : {}) as T;
    },
  };
}

const groups = groupByProject([link("a", 1), link("b", 1), link("b", 2)], projects);
const setup = { runtime: { harness: "codex" } };

test("startReviews makes and starts one thread per project", async () => {
  const rpc = fakeRpc();
  const { started, failed } = await startReviews(rpc, groups, setup, "go");
  expect(failed).toEqual([]);
  expect(started.map((s) => s.projectId)).toEqual(["a", "b"]);
  for (const { threadId, projectId } of started) {
    const open = projectId === "a" ? "review.open" : "review.openMany";
    expect(rpc.methods(threadId)).toEqual(["thread.setSolo", "thread.setInterview", open, "thread.turn.start"]);
  }
  expect(rpc.calls.find(([m]) => m === "thread.turn.start")?.[1]).toMatchObject({ text: "go", detach: true });
});

test("a project that fails leaves no thread and does not stop the others", async () => {
  const rpc = fakeRpc((method) => method === "review.openMany");
  const { started, failed } = await startReviews(rpc, groups, setup, "go");
  expect(started.map((s) => s.projectId)).toEqual(["a"]);
  expect(failed).toEqual([{ projectId: "b", projectName: "B", message: "no review.openMany", opened: false }]);
  expect(rpc.calls.filter(([m]) => m === "thread.delete").map(([, p]) => p.removeWorktree)).toEqual([true]);
});

test("the reused thread takes its project's requests and is never deleted", async () => {
  const reuse = { projectId: "a", threadId: "current" };
  const rpc = fakeRpc();
  const { started } = await startReviews(rpc, groups, setup, "go", reuse);
  expect(started[0]).toEqual({ projectId: "a", threadId: "current" });
  expect(rpc.methods("current")).toEqual(["review.open", "thread.turn.start"]);

  const refused = fakeRpc((method, p) => method === "thread.turn.start" && p.threadId === "current");
  const outcome = await startReviews(refused, groups, setup, "go", reuse);
  expect(outcome.failed.map((f) => [f.projectId, f.opened])).toEqual([["a", true]]);
  expect(refused.methods("current")).not.toContain("thread.delete");
});

test("one batch runs at a time, and its outcome outlives the picker", () => {
  const setup = { runtime: { harness: "codex" }, agents: 3 };
  expect(beginRun(groups, "setup-thread")).toBe(true);
  expect(reviewRun.get().run).toMatchObject({ starting: true, requests: 3, filling: "setup-thread" });
  expect(beginRun(groups, null)).toBe(false);
  expect(reviewRun.get().run.filling).toBe("setup-thread");

  const failures = [{ projectId: "b", projectName: "B", message: "no origin" }];
  endRun(groups, failures, setup);
  const last = reviewRun.get().run;
  expect(last).toMatchObject({ starting: false, filling: null, failures });
  // Only what started leaves the selection.
  expect([...last.taken]).toEqual([link("a", 1).url]);

  // Trying the failed project again keeps the reviewers and runtime.
  expect(retrySetup(last, [groups[1]!])).toEqual(setup);
  expect(retrySetup(last, [groups[0]!])).toBeUndefined();
  clearFailures();
  expect(reviewRun.get().run.failures).toEqual([]);
  expect(retrySetup(reviewRun.get().run, [groups[1]!])).toBeUndefined();
});

test("links opened on an unstarted thread leave the selection and are not retried", () => {
  beginRun(groups, null);
  endRun(groups, [{ projectId: "a", projectName: "A", message: "not started", opened: true }], {
    runtime: { harness: "codex" },
  });
  const last = reviewRun.get().run;
  expect(last.taken.size).toBe(3);
  expect(retrySetup(last, [groups[0]!])).toBeUndefined();
  clearFailures();
});

test("a failure before anything starts is reported for every project", () => {
  const { started, failed } = allFailed(groups, new Error("Not connected"));
  expect(started).toEqual([]);
  expect(failureText(failed)).toBe("Some reviews did not start.\nA: Not connected\nB: Not connected");
});
