// Act-on notifications: what the shell's action buttons do once applied. The
// oldest pending question is the one answered or skipped, matching the card
// the thread would show; a question settled elsewhere makes the action a
// no-op rather than a guess.
// Run with: npm test (bun test tests, no extra dependencies).
import { expect, test } from "bun:test";
import { applyNotificationAction, answerText, pendingQuestion } from "../src/lib/notificationActions";
import type { AgentQuestion } from "../src/lib/questions";

function question(over: Partial<AgentQuestion> = {}): AgentQuestion {
  return {
    questionId: "q1",
    agentId: "a1",
    kind: "text",
    question: "Which database?",
    status: "pending",
    at: "2026-12-12T10:00:00Z",
    ...over,
  };
}

test("the oldest pending question is the one a notification acts on", () => {
  // The thread read model ships questions oldest first; the first pending in
  // array order is the oldest waiting.
  const qs = [
    question({ questionId: "q0", at: "2026-12-12T09:00:00Z", status: "answered" }),
    question({ questionId: "q1", at: "2026-12-12T10:00:00Z" }),
    question({ questionId: "q2", at: "2026-12-12T11:00:00Z" }),
  ];
  expect(pendingQuestion(qs)?.questionId).toBe("q1");
  expect(pendingQuestion([])).toBeUndefined();
  expect(pendingQuestion(undefined)).toBeUndefined();
});

test("answerText trims the reply field and defaults to empty", () => {
  expect(answerText({ threadId: "t", action: "answer", text: "  use sqlite  " })).toBe("use sqlite");
  expect(answerText({ threadId: "t", action: "answer" })).toBe("");
});

/** An rpc that records calls and answers thread.get with the given questions. */
function fakeRpc(questions: AgentQuestion[] = []) {
  const calls: { method: string; params: any }[] = [];
  const rpc = {
    calls,
    call: async (method: string, params: any) => {
      calls.push({ method, params });
      if (method === "thread.get") return { questions };
      return { ok: true };
    },
  };
  return rpc;
}

test("an answer replies to the oldest pending question and never selects options", async () => {
  const rpc = fakeRpc([question()]);
  const out = await applyNotificationAction(rpc as any, { threadId: "t1", action: "answer", text: "use sqlite" });
  expect(out).toBe("answered");
  expect(rpc.calls).toEqual([
    { method: "thread.get", params: { threadId: "t1" } },
    { method: "question.answer", params: { threadId: "t1", questionId: "q1", selected: [], text: "use sqlite" } },
  ]);
});

test("an answer without text is ignored, not guessed", async () => {
  const rpc = fakeRpc([question()]);
  const out = await applyNotificationAction(rpc as any, { threadId: "t1", action: "answer", text: "   " });
  expect(out).toBe("unknown");
  expect(rpc.calls).toEqual([]);
});

test("an answer with no pending question is stale", async () => {
  const rpc = fakeRpc([question({ status: "answered" })]);
  const out = await applyNotificationAction(rpc as any, { threadId: "t1", action: "answer", text: "use sqlite" });
  expect(out).toBe("stale");
  expect(rpc.calls.map((c) => c.method)).toEqual(["thread.get"]);
});

test("skip dismisses the oldest pending question", async () => {
  const rpc = fakeRpc([question()]);
  const out = await applyNotificationAction(rpc as any, { threadId: "t1", action: "dismiss" });
  expect(out).toBe("dismissed");
  expect(rpc.calls.map((c) => c.method)).toEqual(["thread.get", "question.dismiss"]);
  expect(rpc.calls[1].params).toEqual({ threadId: "t1", questionId: "q1" });
});

test("mark seen marks the thread seen without reading it", async () => {
  const rpc = fakeRpc([question()]);
  const out = await applyNotificationAction(rpc as any, { threadId: "t1", action: "seen" });
  expect(out).toBe("seen");
  expect(rpc.calls).toEqual([{ method: "thread.markSeen", params: { threadId: "t1" } }]);
});

test("an action the UI does not know does nothing", async () => {
  const rpc = fakeRpc([question()]);
  const out = await applyNotificationAction(rpc as any, { threadId: "t1", action: "mystery", text: "hi" });
  expect(out).toBe("unknown");
  expect(rpc.calls).toEqual([]);
});
