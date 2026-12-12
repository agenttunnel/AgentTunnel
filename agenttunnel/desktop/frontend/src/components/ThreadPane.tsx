// A split pane's thread, read live: its messages, kept current by the thread's
// durable events. The focused pane keeps the full view (composer, tabs, panels);
// this one is for watching a thread while you work in another. Streamed agent
// output is not shown here, so the pane never paints text the daemon has not
// committed. Click it to focus it and see the live log.

import { memo, useEffect, useRef, useState } from "react";
import type { ThreadState } from "../lib/appTypes";
import type { Rpc } from "../lib/rpc";
import { foldThreadEvent, parseThreadEvent } from "../lib/threadFold";
import { Markdown } from "./Markdown";
import type { Message } from "./Transcript";

/** Messages shown: the newest ones; a long thread reads from its end. */
const SHOWN = 60;
/** Within this many px of the bottom, new messages keep the pane pinned there. */
const PIN_SLACK = 48;
const TERMINAL = new Set(["succeeded", "failed", "cancelled"]);

export const ThreadPane = memo(function ThreadPane({
  rpc,
  resync,
  threadId,
}: {
  rpc: Rpc | null;
  /** Changes after a reconnect, which reads the thread again. */
  resync: number;
  threadId: string;
}) {
  const [thread, setThread] = useState<ThreadState | null>(null);
  const [failed, setFailed] = useState(false);
  const bodyRef = useRef<HTMLDivElement>(null);
  const pinnedRef = useRef(true);

  useEffect(() => {
    if (!rpc) return;
    let stale = false;
    let current: ThreadState | null = null;
    const show = (next: ThreadState) => {
      current = next;
      setThread(next);
    };
    const load = () => {
      rpc
        // Windowed: this pane shows only the newest SHOWN lines, so fetching
        // the whole history would ship megabytes to paint the same delta.
        .call<ThreadState>("thread.get", { threadId, messagesLimit: SHOWN * 2 })
        .then((s) => {
          if (stale) return;
          setFailed(false);
          show(s);
        })
        .catch(() => {
          if (!stale) setFailed(true);
        });
    };
    setThread(null);
    setFailed(false);
    pinnedRef.current = true;
    rpc.call("thread.subscribe", { threadId }).catch(() => undefined);
    // Visible is seen: the same rule the focused view applies on open.
    rpc.call("thread.markSeen", { threadId }).catch(() => undefined);
    load();
    const off = rpc.onThreadEvent((raw) => {
      const ev = parseThreadEvent(raw);
      // Events before the first read are covered by it; the fold needs a base.
      if (!ev || stale || ev.threadId !== threadId || !current) return;
      if (ev.type === "agent.status-changed" && TERMINAL.has(String(ev.payload.status ?? ""))) {
        rpc.call("thread.markSeen", { threadId }).catch(() => undefined);
      }
      const folded = foldThreadEvent(current, ev);
      if (folded.kind === "applied") show(folded.state);
      else if (folded.kind === "refetch") load();
    });
    return () => {
      stale = true;
      off();
    };
  }, [rpc, threadId, resync]);

  // Follow the newest message while the pane is pinned to the bottom.
  useEffect(() => {
    const el = bodyRef.current;
    if (el && pinnedRef.current) el.scrollTop = el.scrollHeight;
  }, [thread]);

  if (failed) return <div className="pane-body"><div className="empty-state err-text">Could not load this thread.</div></div>;
  if (!thread) return <div className="pane-body"><div className="empty-state">Loading…</div></div>;

  const messages = thread.messages ?? [];
  const shown = messages.length > SHOWN ? messages.slice(-SHOWN) : messages;

  return (
    <div
      className="pane-body"
      ref={bodyRef}
      onScroll={(e) => {
        const el = e.currentTarget;
        pinnedRef.current = el.scrollHeight - el.scrollTop - el.clientHeight < PIN_SLACK;
      }}
    >
      {shown.length === 0 && <div className="empty-state">No messages yet.</div>}
      {shown.map((m) => (
        <PaneMessage key={m.id} message={m} />
      ))}
    </div>
  );
});

const PaneMessage = memo(function PaneMessage({ message }: { message: Message }) {
  if (message.author === "user") {
    return (
      <div className="pane-msg user">
        <div className="pane-text">{message.text}</div>
      </div>
    );
  }
  if (message.author === "shell") {
    return (
      <div className="pane-msg shell">
        <pre className="pane-text">{message.text}</pre>
      </div>
    );
  }
  return (
    <div className="pane-msg">
      <div className="pane-author">{message.author}</div>
      <Markdown text={message.text} />
    </div>
  );
});
