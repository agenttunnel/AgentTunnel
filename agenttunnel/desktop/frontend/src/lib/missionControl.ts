// Mission Control's logic, free of React state: which agents lead a thread and
// when its turn started, what decides a thread's details are read again, and
// the per-thread store behind each running line. The store keeps a few lines
// per running thread (not the whole log) and tells a row's listeners only when
// its status label changes, so a streamed chunk re-renders at most one row.

import type { ThreadState, ThreadSummary } from "../App";
import { leadStatus, type LeadStatus } from "../components/TurnActivity";
import { createFrameQueue, dropSnapshotOverlap, pushLiveLine, type LiveLine, type LogChunk } from "./liveLog";

type Agent = NonNullable<ThreadState["agents"]>[string];

/** Lines a running row keeps. Its status reads only the newest lead line. */
export const ROW_LINES = 120;

/** The running agents of a thread, in the order the thread lists them. */
export function runningAgents(thread: Pick<ThreadState, "agents" | "agentOrder">): Agent[] {
  const out: Agent[] = [];
  for (const id of thread.agentOrder ?? []) {
    const a = thread.agents?.[id];
    if (a?.status === "running") out.push(a);
  }
  return out;
}

/** A running turn as its status line reads it. */
export type Turn = {
  /** The running agents with no parent: whose output is the turn's reply. */
  leads: ReadonlySet<string>;
  /** Turn start (ms): the newest user prompt, else the first running agent's start. */
  since: number;
};

/**
 * The thread's turn. Same rule as App's turnStartMs: the turn opens at its
 * user prompt; a thread with no prompt opens at its first running agent.
 */
export function runningTurn(thread: Pick<ThreadState, "agents" | "agentOrder" | "messages">): Turn {
  const running = runningAgents(thread);
  let prompt: { at: string } | undefined;
  for (const m of thread.messages ?? []) if (m.author === "user") prompt = m;
  return {
    leads: new Set(running.filter((a) => !a.parentAgentId).map((a) => a.id)),
    since: prompt ? Date.parse(prompt.at) : Date.parse(running[0]?.startedAt ?? ""),
  };
}

/** The name a question card shows for the agent that asked: its name, else its
 * role's name, else its role. Same rule as App's agentLabel. */
export function askerName(agents: ThreadState["agents"], roleNames: Record<string, string>, agentId: string): string {
  const a = agents?.[agentId];
  return a ? a.name || roleNames[a.role] || a.role : "Agent";
}

/** The summary fields whose change means a thread's details are read again. */
export function detailKey(t: ThreadSummary): string {
  return [t.updatedAt ?? "", t.pendingQuestions ?? 0, t.runningAgents ?? 0].join("\u001e");
}

/** Keeps the newest ROW_LINES lines. The newest lead line stays even when it
 * is older than that, so a long helper run cannot hide the lead's status. */
export function trimLines(lines: LiveLine[], leads: ReadonlySet<string>): LiveLine[] {
  if (lines.length <= ROW_LINES) return lines;
  const cut = lines.length - ROW_LINES;
  for (let i = cut - 1; i >= 0; i--) {
    if (leads.has(lines[i].agentId)) return [lines[i], ...lines.slice(cut)];
  }
  return lines.slice(cut);
}

const DETAIL_CHARS = 80;

/** A status line's detail is one short line, so a long command cannot grow a row. */
function clipStatus(s: LeadStatus): LeadStatus {
  const one = s.detail.replace(/\s+/g, " ").trim();
  const detail = one.length > DETAIL_CHARS ? `${one.slice(0, DETAIL_CHARS - 1)}…` : one;
  return detail === s.detail ? s : { kind: s.kind, detail };
}

type Row = {
  open: boolean;
  /** Bumped on every open and close: a late snapshot or queued chunk from an earlier run is dropped. */
  token: number;
  /** Chunks that arrive while the snapshot loads; merged after it. Null once merged. */
  pending: LogChunk[] | null;
  lines: LiveLine[];
  leads: ReadonlySet<string>;
  since: number;
  status: LeadStatus;
  listeners: Set<() => void>;
};

/**
 * createRunStore holds one component's running rows. A row is open while its
 * thread runs: its persisted log is merged in, then live chunks fold in per
 * animation frame. Only a status change notifies the row's listeners.
 */
export function createRunStore() {
  const rows = new Map<string, Row>();

  const row = (id: string): Row => {
    let r = rows.get(id);
    if (!r) {
      r = {
        open: false,
        token: 0,
        pending: null,
        lines: [],
        leads: new Set(),
        since: Number.NaN,
        status: { kind: "starting", detail: "" },
        listeners: new Set(),
      };
      rows.set(id, r);
    }
    return r;
  };

  const refresh = (r: Row) => {
    const next = clipStatus(leadStatus(r.lines, r.leads, r.since));
    if (next.kind === r.status.kind && next.detail === r.status.detail) return;
    r.status = next;
    for (const listener of r.listeners) listener();
  };

  // Live chunks land at most once per frame; a chunk whose row was closed or
  // reopened since it was queued is dropped by its token.
  const queue = createFrameQueue<{ r: Row; token: number; chunk: LogChunk }>((items) => {
    const touched = new Set<Row>();
    for (const { r, token, chunk } of items) {
      if (!r.open || r.token !== token || r.pending) continue;
      r.lines = trimLines(pushLiveLine(r.lines, chunk), r.leads);
      touched.add(r);
    }
    for (const r of touched) refresh(r);
  });

  const closeRow = (r: Row) => {
    if (!r.open) return;
    r.open = false;
    r.token += 1;
    r.pending = null;
    r.lines = [];
    refresh(r);
  };

  return {
    /** Listens to one row's status; the listener runs only when that label changes. */
    subscribe(id: string, listener: () => void): () => void {
      const r = row(id);
      r.listeners.add(listener);
      return () => {
        r.listeners.delete(listener);
      };
    },
    status: (id: string): LeadStatus => row(id).status,
    since: (id: string): number => row(id).since,
    isOpen: (id: string): boolean => rows.get(id)?.open === true,

    /** Starts a row's buffer. Live chunks wait until the snapshot merges.
     * Returns the token the snapshot must carry. */
    open(id: string): number {
      const r = row(id);
      r.open = true;
      r.token += 1;
      r.pending = [];
      r.lines = [];
      refresh(r);
      return r.token;
    },

    /** Merges a thread's persisted log, then the chunks that arrived with it. */
    snapshot(id: string, token: number, entries: LogChunk[]): void {
      const r = rows.get(id);
      if (!r || !r.open || r.token !== token || !r.pending) return;
      const fresh = dropSnapshotOverlap(entries, r.pending);
      r.pending = null;
      r.lines = trimLines([...entries, ...fresh].reduce<LiveLine[]>(pushLiveLine, []), r.leads);
      refresh(r);
    },

    /** Routes one live chunk to its thread's row; a thread without one drops it. */
    frame(id: string, chunk: LogChunk): void {
      const r = rows.get(id);
      if (!r || !r.open) return;
      if (r.pending) r.pending.push(chunk);
      else queue.push({ r, token: r.token, chunk });
    },

    /** Sets the turn a row's status reads. */
    setTurn(id: string, turn: Turn): void {
      const r = row(id);
      r.leads = turn.leads;
      r.since = turn.since;
      refresh(r);
    },

    /** Closes a row: its lines go and its chunks are dropped. */
    close(id: string): void {
      const r = rows.get(id);
      if (r) closeRow(r);
    },

    /** Closes every row outside `keep`, and forgets a closed thread nothing listens to. */
    retain(keep: ReadonlySet<string>): void {
      for (const [id, r] of rows) {
        if (keep.has(id)) continue;
        closeRow(r);
        if (r.listeners.size === 0) rows.delete(id);
      }
    },

    /** Closes every row; the next open starts from a fresh snapshot. */
    closeAll(): void {
      for (const r of rows.values()) closeRow(r);
    },
  };
}

export type RunStore = ReturnType<typeof createRunStore>;
