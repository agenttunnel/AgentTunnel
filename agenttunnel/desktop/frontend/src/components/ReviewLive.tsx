import { memo, useMemo, useState } from "react";
import type { AgentQuestion } from "../lib/questions";
import type { TokenUsage } from "../lib/usage";
import { AgentTree, type DetailTab, type TreeAgentFull } from "./AgentTree";
import { LiveLog } from "./LiveLog";

const noop = () => {};

/**
 * The Review tab's window onto the team while it works: who is doing what
 * (the same live rows as the Agents panel) and the streamed log beneath. The
 * diff under it refreshes as tool calls finish. Shown only while an agent runs.
 */
export const ReviewLive = memo(function ReviewLive({
  threadId,
  agents,
  questions,
  usage,
  roleNames,
  onOpen,
  onStop,
}: {
  threadId: string;
  agents: TreeAgentFull[];
  questions?: AgentQuestion[] | null;
  usage: Record<string, { usage: TokenUsage }> | null | undefined;
  roleNames: Record<string, string>;
  onOpen: (id: string, tab?: DetailTab) => void;
  onStop: (id: string) => void;
}) {
  const [logOpen, setLogOpen] = useState(true);
  const byId = useMemo(() => Object.fromEntries(agents.map((a) => [a.id, a])), [agents]);
  const working = agents.filter((a) => a.status === "running").length;
  return (
    <div className="activity review-live">
      <div className="act-head">
        <span className="act-led" aria-hidden="true" />
        <span className="act-label">
          {working} {working === 1 ? "agent" : "agents"} working · changes update live
        </span>
        <button
          type="button"
          className="act-toggle"
          onClick={() => setLogOpen((o) => !o)}
          aria-expanded={logOpen}
          title={logOpen ? "Hide the live log" : "Show the live log"}
        >
          {logOpen ? "▾" : "▸"} Log
        </button>
      </div>
      <div className="review-live-team">
        <AgentTree
          threadId={threadId}
          agents={agents}
          questions={questions}
          usage={usage}
          roleNames={roleNames}
          onOpen={onOpen}
          onStop={onStop}
        />
      </div>
      {logOpen && <LiveLog onLines={noop} agents={byId} threadId={threadId} />}
    </div>
  );
});
