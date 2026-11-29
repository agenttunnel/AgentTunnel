/**
 * The aside's collapsed rail: the thread at a glance in the 44px strip. Each
 * item opens the view it summarises, so the rail is a shortcut, not a second
 * source of truth. The counts are the thread summary's, the same ones the
 * sidebar and the attention title read.
 */
export function AsideRail({
  running,
  questions,
  tokens,
  onAgents,
  onQuestions,
  onUsage,
}: {
  running: number;
  questions: number;
  /** Formatted total token count, e.g. "12k". */
  tokens: string;
  onAgents: () => void;
  onQuestions: () => void;
  onUsage: () => void;
}) {
  return (
    <div className="aside-rail" aria-label="Thread at a glance">
      <button
        type="button"
        className="rail-item"
        title={`${running} ${running === 1 ? "agent" : "agents"} running`}
        aria-label={`${running} agents running. Open Agents`}
        onClick={onAgents}
      >
        <span className={`dot ${running > 0 ? "running" : "idle"}`} />
        <b>{running}</b>
      </button>
      {questions > 0 && (
        <button
          type="button"
          className="rail-item attention"
          title={`${questions} ${questions === 1 ? "question" : "questions"} waiting for you. Open chat`}
          aria-label={`${questions} questions waiting. Open chat`}
          onClick={onQuestions}
        >
          <span className="rail-mark">?</span>
          <b>{questions}</b>
        </button>
      )}
      <button
        type="button"
        className="rail-item"
        title="Token usage"
        aria-label={`${tokens} tokens. Open Token usage`}
        onClick={onUsage}
      >
        <span className="rail-mark">Σ</span>
        <b>{tokens}</b>
      </button>
    </div>
  );
}
