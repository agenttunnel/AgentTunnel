import { memo } from "react";
import { MOD } from "../lib/navKeys";

/**
 * The empty chat: the keys worth knowing on day one, and how the thread is set
 * up, with a way back to the setup.
 * `part` splits it around the composer when the box sits mid-pane: the intro
 * above it, the keys below.
 */
export const EmptyChat = memo(function EmptyChat({
  mode,
  part = "all",
  summary,
  onChangeSetup,
}: {
  part?: "all" | "intro" | "rest";
  mode: "team" | "solo" | "plan" | "design" | "interview";
  summary: string;
  onChangeSetup: () => void;
}) {
  const rest = (
    <>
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
