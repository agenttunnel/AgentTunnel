import { memo, useEffect, useMemo, useRef, useState } from "react";
import { liveLogStore, useStreamingLine, type LiveLine, type ReplySource } from "../lib/liveLog";
import { useStoreField } from "../lib/store";
import { Markdown } from "./Markdown";
import { PathText } from "./PathText";
import { ToolRow } from "./ToolRow";
import { agentStopped } from "../lib/toolCalls";
import { groupToolSteps, stableRowKeys } from "../lib/toolSteps";
import { setAgentFocus, useFocusedAgent } from "../lib/agentLive";

// The log box is much shorter than the transcript, so its pill shows sooner.
const LOGS_TOP_SHOW = 80;
// Output this close to the end counts as "at the bottom" for the log pills.
const LOGS_BOTTOM_SHOW = 48;

/** How many of the newest rows (a plain line, or a step) the activity box renders. */
const SHOWN = 60;

type Agents = Record<string, { status?: string; name?: string; role?: string } | undefined> | undefined;

/** One text, reasoning, or raw log line. Memoized on the line object: only
 * the line a chunk grew gets a new object, so only its markdown is parsed again. */
const LiveLogEntry = memo(function LiveLogEntry({ line }: { line: LiveLine }) {
  return line.kind === "text" || line.kind === "reasoning" ? (
    <div className={`act-md ${line.kind}`}>
      <Markdown text={line.text} />
    </div>
  ) : (
    <div className={`log-line ${line.kind}`}>
      <PathText text={line.text} />
    </div>
  );
});

/** Stable React key for a log line: a call is keyed by its tool id, so its
 *  card survives the log being refetched. */
const lineKey = (l: LiveLine) => (l.tool ? `tool:${l.agentId}:${l.tool.id}` : String(l.id));

/**
 * The reply row inside the current turn, where the final message lands. It
 * uses the message row's markup, so when the final message replaces it the
 * transcript keeps its place. `onGrow` lets the transcript follow it.
 */
export const StreamingReply = memo(function StreamingReply({
  source,
  onGrow,
}: {
  source: ReplySource;
  onGrow: () => void;
}) {
  const line = useStreamingLine(source);
  const text = line?.text;
  useEffect(() => {
    if (text !== undefined) onGrow();
  }, [text, onGrow]);
  if (!line) return null;
  return (
    <div className="msg answer streaming" aria-busy="true">
      <div className="who">
        <span className="role">{source.author}</span>
      </div>
      <div className="body">
        <Markdown text={line.text} />
      </div>
    </div>
  );
});

/**
 * The body of the "Working" box: the open thread's streamed output. It reads
 * liveLogStore itself, so a streamed chunk re-renders this log and not App.
 * `onLines` runs after the line count changes, so the transcript can follow.
 * `reply` is the reply streaming into the transcript, which is not repeated here.
 */
export const LiveLog = memo(function LiveLog({
  onLines,
  agents,
  reply,
  threadId,
}: {
  onLines: () => void;
  reply?: ReplySource | null;
  /** The open thread's agents, so a card still marked running can show "stopped". */
  agents?: Agents;
  /** The open thread, so an agent selected in the Agents panel narrows the log to it. */
  threadId?: string | null;
}) {
  const all = useStoreField(liveLogStore, "lines");
  const only = useFocusedAgent(threadId);
  const live = useMemo(() => (only ? all.filter((l) => l.agentId === only) : all), [all, only]);
  const onlyAgent = only ? agents?.[only] : undefined;
  const replyId = useStreamingLine(reply)?.id;
  // Row keys outlive the 400-line head trim: a step keeps its key while any of
  // its calls remain, so its open state and cards are not rebuilt per line.
  const keysRef = useRef<ReadonlyMap<string, string>>(new Map());
  // The reply is excluded before grouping, so the calls on either side of it
  // still form one step. Rows are windowed after grouping, so a step's count
  // is never cut short.
  const { rows, keys } = useMemo(() => {
    const grouped = groupToolSteps(replyId === undefined ? live : live.filter((l) => l.id !== replyId));
    const stable = stableRowKeys(grouped, lineKey, keysRef.current);
    keysRef.current = stable.next;
    return { rows: grouped, keys: stable.keys };
  }, [live, replyId]);
  const lastRow = rows[rows.length - 1];
  const visibleKeys = keys.slice(-SHOWN);
  // Live log follows the newest output, unless the user scrolled up to read.
  // Opening the box jumps to the newest output.
  const actBodyRef = useRef<HTMLDivElement | null>(null);
  const opened = useRef(true);
  // Read during render, before this update commits: it is where the user was
  // before the new output lands. Reading it after the commit would count the
  // new rows, so a lone card turning into a step would stop the follow.
  const pre = actBodyRef.current;
  const followTail = !pre || pre.scrollHeight - pre.scrollTop - pre.clientHeight < LOGS_BOTTOM_SHOW;
  // Only the edges are stored, so scrolling re-renders when a jump pill should
  // mount or unmount — not on every pixel of the log.
  const [logsAtTop, setLogsAtTop] = useState(false);
  const [logsAtBottom, setLogsAtBottom] = useState(true);
  useEffect(() => {
    const opening = opened.current;
    opened.current = false;
    const el = actBodyRef.current;
    if (!el) return;
    if (opening || followTail) el.scrollTop = el.scrollHeight;
    setLogsAtTop(el.scrollTop > LOGS_TOP_SHOW);
    setLogsAtBottom(el.scrollHeight - el.scrollTop - el.clientHeight < LOGS_BOTTOM_SHOW);
  }, [live]);
  useEffect(() => {
    onLines();
  }, [live.length, onLines]);

  const logsScrollToTop = () => {
    const el = actBodyRef.current;
    if (el) el.scrollTo({ top: 0, behavior: "smooth" });
  };

  const logsScrollToBottom = () => {
    const el = actBodyRef.current;
    if (el) el.scrollTo({ top: el.scrollHeight, behavior: "smooth" });
  };

  return (
    <div
      className="act-body"
      ref={actBodyRef}
      onScroll={(e) => {
        const el = e.currentTarget;
        setLogsAtTop(el.scrollTop > LOGS_TOP_SHOW);
        setLogsAtBottom(el.scrollHeight - el.scrollTop - el.clientHeight < LOGS_BOTTOM_SHOW);
      }}
    >
      {/* Zero-height sticky anchor: the jump-to-top pill
          overlays the log instead of pushing lines down. */}
      <div className="scroll-top-anchor">
        {logsAtTop && (
          <button
            type="button"
            className="scroll-top"
            onClick={logsScrollToTop}
            aria-label="Jump to start of logs"
            title="Jump to start of logs"
          >
            ↑
          </button>
        )}
      </div>
      {only && (
        <div className="log-only">
          <span>
            Only <b>{onlyAgent?.name || onlyAgent?.role || only}</b>
          </span>
          <button type="button" onClick={() => setAgentFocus(null)}>
            Show all agents
          </button>
        </div>
      )}
      {live.length === 0 && <div className="log-line raw">Waiting for output…</div>}
      {rows.slice(-SHOWN).map((row, i) => {
        const key = visibleKeys[i];
        if (row.type === "line" && !row.line.tool) return <LiveLogEntry key={key} line={row.line} />;
        const members = row.type === "step" ? row.lines : [row.line];
        const stopped = agentStopped(agents?.[members[0].agentId]?.status);
        // Open while a call runs or while it is the trailing row of a running agent.
        const live = !stopped && (row === lastRow || members.some((l) => l.tool?.status === "running"));
        return (
          <ToolRow
            key={key}
            lines={members}
            kind={row.type === "step" ? row.kind : null}
            stopped={stopped}
            live={live}
          />
        );
      })}
      {!logsAtBottom && (
        <button
          type="button"
          className="scroll-bottom"
          onClick={logsScrollToBottom}
          aria-label="Jump to latest log output"
          title="Jump to latest log output"
        >
          ↓
        </button>
      )}
    </div>
  );
});
