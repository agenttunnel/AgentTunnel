import { memo } from "react";
import { MOD } from "../lib/navKeys";

export const STARTERS = [
  "Explain how this codebase is organized and where to start reading.",
  "Find a bug in this project, explain it, and fix it with a test.",
  "Add tests for the least-covered module.",
  "Review the uncommitted changes and suggest improvements.",
];

const PLAN_STARTERS = [
  "Plan how to add a feature to this project: what it touches, in what order, and how to verify each step.",
  "Plan a refactor of the module that hurts most to change. Keep every step shippable on its own.",
  "Plan how to find and fix the root cause of a flaky test.",
  "Plan a migration to a newer version of our main dependency, with a rollback path.",
];

const DESIGN_STARTERS = [
  "Diagram how the main parts of this project fit together.",
  "Draw the request path from the UI to the daemon and back.",
  "Sketch the data model behind threads and turns.",
];

const INTERVIEW_STARTERS = [
  "Take in this PR, then walk me through it.",
  "What is the riskiest part of this change?",
  "What did you leave out, and why?",
];

/**
 * The empty chat: what to do first. A starter fills the composer (it never
 * sends); the keys are the few worth knowing on day one. The summary says how
 * the thread is set up, with a way back to the setup.
 * `part` splits it around the composer when the box sits mid-pane: the intro
 * above it, the starters and keys below.
 */
export const EmptyChat = memo(function EmptyChat({
  mode,
  part = "all",
  summary,
  onChangeSetup,
  onStarter,
}: {
  part?: "all" | "intro" | "rest";
  mode: "team" | "solo" | "plan" | "design" | "interview";
  summary: string;
  onChangeSetup: () => void;
  onStarter: (text: string) => void;
}) {
  const starters =
    mode === "interview"
      ? INTERVIEW_STARTERS
      : mode === "plan"
        ? PLAN_STARTERS
        : mode === "design"
          ? DESIGN_STARTERS
          : STARTERS;
  const rest = (
    <>
      <div className="starters" role="list" aria-label="Starter prompts">
        {starters.map((s) => (
          <button key={s} type="button" role="listitem" className="starter" onClick={() => onStarter(s)}>
            {s}
          </button>
        ))}
      </div>
      <dl className="empty-keys">
        <div>
          <dt>
            <kbd>@</kbd>
          </dt>
          <dd>attach a file</dd>
        </div>
        <div>
          <dt>
            <kbd>/</kbd>
          </dt>
          <dd>commands</dd>
        </div>
        <div>
          <dt>
            <kbd>{MOD}K</kbd>
          </dt>
          <dd>jump anywhere</dd>
        </div>
        <div>
          <dt>
            <kbd>{MOD}T</kbd>
          </dt>
          <dd>hold to dictate</dd>
        </div>
      </dl>
    </>
  );
  if (part === "rest") return <div className="empty-chat chat-rest">{rest}</div>;
  return (
    <div className="stream-empty empty-chat">
      <img src="/brand-mark.svg" alt="" />
      <div className="stream-empty-title">
        {mode === "plan" ? "What should we plan?" : mode === "design" ? "What should we design?" : "What should we work on?"}
      </div>
      <div className="stream-empty-sub">
        {mode === "interview"
          ? "Ask the PR anything: why it was done this way, what it risks, what it left out."
          : mode === "solo"
          ? "Describe the task. One agent runs the whole turn."
          : mode === "plan"
            ? "Describe the goal. Planners read the repo and draft a plan; reply to revise it. Nothing is changed."
            : mode === "design"
              ? "Describe the system. A designer draws it as diagrams you can edit; nothing is changed."
              : "Describe the task. The orchestrator plans it and dispatches your team."}
      </div>
      <div className="empty-setup">
        <span>{summary}</span>
        <button type="button" onClick={onChangeSetup}>
          Change setup
        </button>
      </div>
      {part === "all" && rest}
    </div>
  );
});
