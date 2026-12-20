import { useState } from "react";
import type { ThreadSummary } from "../lib/appTypes";
import { MODE_LABEL } from "../lib/modeStyle";
import { modeOf, nextStages, pipelineOf, STAGES, type Mode } from "../lib/pipeline";
import type { Rpc } from "../lib/rpc";
import { ArtifactList } from "./ArtifactList";

/** The forward button for each handoff. A stage can hand on to more than one (a design to a plan or an implement). */
const FORWARD: Partial<Record<Mode, Partial<Record<Mode, string>>>> = {
  design: { plan: "Turn into a plan", implement: "Implement this design" },
  plan: { implement: "Implement this plan" },
  implement: { review: "Review this implementation" },
};

function forwardLabel(stage: Mode, to: Mode): string {
  return FORWARD[stage]?.[to] ?? "";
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
 * Design → Plan → Implement → Review as one strip above a thread. Each stage that exists is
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
  // The open form: the stage a forward handoff goes to, or "back".
  const [form, setForm] = useState<Mode | "back" | null>(null);
  const [text, setText] = useState("");
  const [sending, setSending] = useState(false);
  const [showArtifacts, setShowArtifacts] = useState(false);

  const self = threads.find((t) => t.id === threadId);
  if (!self || self.parentThreadId) return null;
  const chain = pipelineOf(threads, threadId);
  const stage = modeOf(self);
  const targets = nextStages(stage);
  const prev = self.pipelineFrom ? threads.find((t) => t.id === self.pipelineFrom) : undefined;
  const hasNext = targets.some((t) => chain[t]);
  // A thread outside any pipeline shows the strip only once it has output to
  // hand on: a standalone review has nowhere to send it.
  if (!self.pipelineFrom && !hasNext && (!ready || targets.length === 0)) return null;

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
              mode: form ?? undefined,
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
                  className={`pl-stage stage-${s}${t.id === threadId ? " on" : ""}`}
                  aria-current={t.id === threadId ? "step" : undefined}
                  title={busy ? `${t.title} (working)` : t.title}
                  onClick={() => t.id !== threadId && onOpenThread(t.id)}
                >
                  <span className={`pl-dot${busy ? " busy" : ""}`} aria-hidden="true" />
                  <span className="pl-name">{MODE_LABEL[s]}</span>
                  <span className="pl-title">{t.title}</span>
                </button>
              ) : (
                <span className="pl-stage empty">
                  <span className="pl-dot" aria-hidden="true" />
                  <span className="pl-name">{MODE_LABEL[s]}</span>
                </span>
              )}
            </li>
          );
        })}
      </ol>
      <div className="pl-actions">
        <button
          type="button"
          className={`ghost sm${showArtifacts ? " on" : ""}`}
          aria-pressed={showArtifacts}
          onClick={() => setShowArtifacts((v) => !v)}
        >
          Artifacts
        </button>
        {prev && (
          <button type="button" className="ghost sm" onClick={() => setForm(form === "back" ? null : "back")}>
            ← Send back to {MODE_LABEL[modeOf(prev)].toLowerCase()}
          </button>
        )}
        {targets.map((to) => (
          <button
            key={to}
            type="button"
            className="primary sm"
            disabled={!!blocked}
            title={blocked || undefined}
            onClick={() => setForm(form === to ? null : to)}
          >
            {forwardLabel(stage, to)} →
          </button>
        ))}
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
                if (form !== "back" || text.trim()) void submit();
              } else if (e.key === "Escape") setForm(null);
            }}
            placeholder={
              form === "back"
                ? `What should the ${prev ? MODE_LABEL[modeOf(prev)].toLowerCase() : ""} change?`
                : "Anything to add for the next stage? (optional)"
            }
          />
          <div className="pl-form-foot">
            <button type="button" className="ghost sm" onClick={() => setForm(null)}>
              Cancel
            </button>
            <button type="submit" className="primary sm" disabled={sending || (form === "back" && !text.trim())}>
              {sending ? "Sending…" : form && form !== "back" ? forwardLabel(stage, form) : "Send back"}
            </button>
          </div>
        </form>
      )}
      {showArtifacts && (
        // Refetched when a turn ends: a stage's artifact is written when its turn finishes.
        <div className="pl-artifacts">
          <ArtifactList rpc={rpc} scope={{ threadId }} reloadKey={working} onOpenThread={onOpenThread} />
        </div>
      )}
    </nav>
  );
}
