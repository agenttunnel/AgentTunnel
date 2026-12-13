// The deciding status: decisions (questions, verdicts, approvals folded into
// one count) outrank running, and rows without the field keep asking as the
// question fallback.
import { expect, test } from "bun:test";
import { needsAttention, STATUS_LABEL, threadStatus } from "../src/lib/threadStatus";

test("deciding outranks running and reads as needs-you", () => {
  const t = { messages: 3, runningAgents: 2, decisions: 1 };
  expect(threadStatus(t)).toBe("deciding");
  expect(STATUS_LABEL.deciding).toBe("Needs you");
  expect(needsAttention("deciding")).toBe(true);
});

test("a question-only row without the decisions field still reads asking", () => {
  const t = { messages: 3, pendingQuestions: 2 };
  expect(threadStatus(t)).toBe("asking");
  expect(STATUS_LABEL.asking).toBe("Needs you");
  expect(needsAttention("asking")).toBe(true);
});

test("a zero decisions count falls through to the rest", () => {
  expect(threadStatus({ messages: 3, runningAgents: 1, decisions: 0 })).toBe("running");
  expect(threadStatus({ messages: 3, unseen: true, decisions: 0 })).toBe("unseen");
  expect(threadStatus({ messages: 5, decisions: 0 })).toBe("idle");
});

test("an open thread keeps only a live question as a decision", () => {
  // What App.tsx feeds the breadcrumb and PaneLayout for the thread being
  // read: the unread legs are discharged, so the folded count is rebuilt
  // from the live questions alone.
  expect(threadStatus({ messages: 3, unseen: false, decisions: 0, pendingQuestions: 0 })).toBe("idle");
  expect(threadStatus({ messages: 3, unseen: false, decisions: 2, pendingQuestions: 2 })).toBe("deciding");
  // Without the override the stale folded count would win over the live view.
  expect(threadStatus({ messages: 3, unseen: false, decisions: 1, pendingQuestions: 0 })).toBe("deciding");
});

test("unseen and quiet statuses keep their labels and attention", () => {
  expect(STATUS_LABEL.unseen).toBe("Done");
  expect(needsAttention("unseen")).toBe(true);
  expect(needsAttention("running")).toBe(false);
  expect(needsAttention("idle")).toBe(false);
});
