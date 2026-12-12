// Act-on notifications: what the/notification actions mean once the desktop
// shell reports them (desktop/notify.go emits at:notification-action). Pure
// here so the wiring stays thin; the rpc is whatever app passes.
//
// A question's notification carries a reply field (Answer) and a Skip
// action; a finished turn's carries Mark seen. Answering from the
// notification applies to the thread's oldest pending question, matching the
// card the thread would show. A question answered or seen elsewhere is stale:
// the action does nothing rather than guessing at a newer state.

import type { Rpc } from "./rpc";
import type { AgentQuestion } from "./questions";
import type { ThreadState } from "./appTypes";

/** A notification action as the shell reports it. */
export type NotificationAction = {
  threadId: string;
  /** The action that ran: "answer" (the reply field), "dismiss" (Skip), "seen",
   * or a category the UI does not know. */
  action: string;
  /** The reply field's text, for an answer given inline. */
  text?: string;
};

/** What applying an action did. */
export type ActionOutcome = "answered" | "dismissed" | "seen" | "stale" | "unknown";

/** The question a notification acts on: the oldest still pending. */
export function pendingQuestion(questions: AgentQuestion[] | null | undefined): AgentQuestion | undefined {
  return (questions ?? []).find((q) => q.status === "pending");
}

/** The text an inline answer sends: the reply field, trimmed. */
export function answerText(action: NotificationAction): string {
  return (action.text ?? "").trim();
}

/** Applies one notification action without opening the app. */
export async function applyNotificationAction(rpc: Rpc, action: NotificationAction): Promise<ActionOutcome> {
  switch (action.action) {
    case "answer": {
      const text = answerText(action);
      if (text === "") return "unknown";
      const state = await rpc.call<ThreadState>("thread.get", { threadId: action.threadId });
      const q = pendingQuestion(state.questions);
      if (!q) return "stale";
      await rpc.call("question.answer", {
        threadId: action.threadId,
        questionId: q.questionId,
        selected: [],
        text,
      });
      return "answered";
    }
    case "dismiss": {
      const state = await rpc.call<ThreadState>("thread.get", { threadId: action.threadId });
      const q = pendingQuestion(state.questions);
      if (!q) return "stale";
      await rpc.call("question.dismiss", { threadId: action.threadId, questionId: q.questionId });
      return "dismissed";
    }
    case "seen": {
      await rpc.call("thread.markSeen", { threadId: action.threadId });
      return "seen";
    }
    default:
      return "unknown";
  }
}
