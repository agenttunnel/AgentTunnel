import { useState } from "react";
import type { ThreadSummary } from "../App";
import { modeOf, nextStage, pipelineOf, STAGES, type Mode } from "../lib/pipeline";
import type { Rpc } from "../lib/rpc";

const LABEL: Record<Mode, string> = { design: "Design", plan: "Plan", implement: "Implement", review: "Review" };

/** The forward handoff's label: first time it opens the next stage, after that it updates it. */
function forwardLabel(stage: Mode, hasNext: boolean): string {
  if (stage === "plan") return hasNext ? "Send revision to build" : "Build this plan";
  return hasNext ? "Ask for another review" : "Review this build";
}

export type PipelineBarProps = {
  rpc: Rpc;
  threads: ThreadSummary[];
  threadId: string;
  /** The thread's own turn is running: its output is not ready to hand on. */
  working: boolean;
  /** The plan stage has a plan; the build stage has run. Gates the forward step. */
  ready: boolean;
  /** The harness a new review runs on; empty lets the daemon pick from the roles. */
  reviewHarness?: string;
  onOpenThread: (id: string) => void;
  onThreadsChanged: () => void;
  onError: (message: string) => void;
};

/**
 * Plan → Build → Review as one strip above a thread. Each stage that exists is
 * a link to its thread; the actions hand this stage's output forward (opening
 * the next stage the first time) or send a note back to the stage before.
 * Either way the user lands on the thread that received the work.
 */
export function PipelineBar({
  rpc,
  threads,
  threadId,
  working,
  ready,
  reviewHarness,
  onOpenThread,
  onThreadsChanged,
  onError,
}: PipelineBarProps) {
  const [form, setForm] = useState<"forward" | "back" | null>(null);
  const [text, setText] = useState("");
  const [sending, setSending] = useState(false);

  const self = threads.find((t) => t.id === threadId);
  if (!self || self.parentThreadId) return null;
  const chain = pipelineOf(threads, threadId);
  const stage = modeOf(self);
  const next = nextStage(stage);
  const prev = self.pipelineFrom ? threads.find((t) => t.id === self.pipelineFrom) : undefined;
  const hasNext = !!(next && chain[next]);
  // A thread outside any pipeline shows the strip only once it has output to
  // hand on: a standalone review has nowhere to send it.
  if (!self.pipelineFrom && !hasNext && (!ready || !next)) return null;

  const blocked = working
    ? "Wait for this turn to finish."
    : !ready
      ? stage === "plan"
        ? "Run a plan turn first."
        : "Run a turn first."
      : "";

  const submit = async () => {
    setSending(true);
    try {
      const res =
        form === "back"
          ? await rpc.call<{ threadId: string }>("pipeline.return", { threadId, text: text.trim() })
          : await rpc.call<{ threadId: string }>("pipeline.advance", {
              threadId,
              note: text.trim(),
              harness: stage === "implement" && !hasNext ? reviewHarness || undefined : undefined,
            });
      setForm(null);
      setText("");
      onThreadsChanged();
      onOpenThread(res.threadId);
    } catch (e) {
      onError(e instanceof Error ? e.message : String(e));
    } finally {
      setSending(false);
    }
  };

  return (
    <nav className="pipeline" aria-label="Pipeline">
      <ol className="pl-stages">
        {STAGES.filter((s) => s !== "design" || chain.design).map((s, i) => {
          const t = chain[s];
          const busy = (t?.runningAgents ?? 0) > 0;
          return (
            <li key={s}>
              {i > 0 && <span className="pl-arrow" aria-hidden="true">→</span>}
              {t ? (
                <button
                  type="button"
                  className={`pl-stage${t.id === threadId ? " on" : ""}`}
                  aria-current={t.id === threadId ? "step" : undefined}
                  title={busy ? `${t.title} (working)` : t.title}
                  onClick={() => t.id !== threadId && onOpenThread(t.id)}
                >
                  <span className={`pl-dot${busy ? " busy" : ""}`} aria-hidden="true" />
                  <span className="pl-name">{LABEL[s]}</span>
                  <span className="pl-title">{t.title}</span>
                </button>
              ) : (
                <span className="pl-stage empty">
                  <span className="pl-dot" aria-hidden="true" />
                  <span className="pl-name">{LABEL[s]}</span>
                </span>
              )}
            </li>
          );
        })}
      </ol>
      <div className="pl-actions">
        {prev && (
          <button type="button" className="ghost sm" onClick={() => setForm(form === "back" ? null : "back")}>
            ← Send back to {LABEL[modeOf(prev)].toLowerCase()}
          </button>
        )}
        {next && (
          <button
            type="button"
            className="primary sm"
            disabled={!!blocked}
            title={blocked || undefined}
            onClick={() => setForm(form === "forward" ? null : "forward")}
          >
            {forwardLabel(stage, hasNext)} →
          </button>
        )}
      </div>
      {form && (
        <form
          className="pl-form"
          onSubmit={(e) => {
            e.preventDefault();
            void submit();
          }}
        >
          <textarea
            autoFocus
            rows={2}
            value={text}
            onChange={(e) => setText(e.target.value)}
            onKeyDown={(e) => {
              if (e.key === "Enter" && !e.shiftKey && !e.nativeEvent.isComposing) {
                e.preventDefault();
                if (form === "forward" || text.trim()) void submit();
              } else if (e.key === "Escape") setForm(null);
            }}
            placeholder={
              form === "back"
                ? `What should the ${prev ? LABEL[modeOf(prev)].toLowerCase() : ""} change?`
                : "Anything to add for the next stage? (optional)"
            }
          />
          <button type="submit" className="primary sm" disabled={sending || (form === "back" && !text.trim())}>
            {sending ? "Sending…" : form === "back" ? "Send back" : forwardLabel(stage, hasNext)}
          </button>
          <button type="button" className="ghost sm" onClick={() => setForm(null)}>
            Cancel
          </button>
        </form>
      )}
    </nav>
  );
}
