// Mission Control's logic, free of React state: which agents lead a thread and
// when its turn started, what decides a thread's details are read again, and
// the per-thread store behind each running line. The store keeps a few lines
// per running thread (not the whole log) and tells a row's listeners only when
// its status label changes, so a streamed chunk re-renders at most one row.

import type { ThreadState, ThreadSummary } from "./appTypes";
import { leadStatus, type LeadStatus } from "../components/TurnActivity";
import { placeOf } from "./threads";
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

/**
 * The summary fields whose change means a thread's details are read again.
 * updatedAt moves on every durable event (usage, tasks, mailbox), so it counts
 * only for an idle thread; a running one is re-read on its lifecycle events.
 */
export function detailKey(t: ThreadSummary): string {
  const running = t.runningAgents ?? 0;
  return [t.pendingQuestions ?? 0, running, running === 0 ? (t.updatedAt ?? "") : ""].join("\u001e");
}

/** Events that can change a thread's leads, turn start or questions. Output and usage never do. */
const DETAIL_EVENTS: ReadonlySet<string> = new Set([
  "agent.status-changed",
  "agent.task-dispatched",
  "thread.message-sent",
  "thread.leads-set",
  "thread.subthread-spawned",
  "thread.question-asked",
  "thread.question-closed",
]);

/** Whether a thread event means the thread's details must be read again. */
export function changesDetails(eventType: string): boolean {
  return DETAIL_EVENTS.has(eventType);
}

/** Keeps the newest ROW_LINES lines, plus the newest line of each agent that
 * fell before the cut. A status never depends on which agent leads (the trim can
 * run before the turn is known), and the extra lines are bounded by the agent count. */
export function trimLines(lines: LiveLine[]): LiveLine[] {
  if (lines.length <= ROW_LINES) return lines;
  const cut = lines.length - ROW_LINES;
  const newestBefore = new Map<string, number>();
  for (let i = 0; i < cut; i++) newestBefore.set(lines[i].agentId, i);
  const head = [...newestBefore.values()].sort((a, b) => a - b).map((i) => lines[i]);
  return [...head, ...lines.slice(cut)];
}

/** Orders items as `shown` ordered their ids, keeping each in its place; new ids
 * come after, in the order given. A card does not move under the pointer. */
export function keepOrder<T extends { id: string }>(shown: readonly string[], items: readonly T[]): T[] {
  const byId = new Map(items.map((t): [string, T] => [t.id, t]));
  const kept = shown.flatMap((id) => byId.get(id) ?? []);
  const seen = new Set(shown);
  return [...kept, ...items.filter((t) => !seen.has(t.id))];
}

/** The threads whose place is one of `places`: General or a configured project.
 * A thread with no place (or a removed project) is left out. */
export function threadsInPlaces<T extends { projectId?: string; general?: boolean }>(
  threads: readonly T[],
  places: ReadonlySet<string>,
): T[] {
  return threads.filter((t) => {
    const place = placeOf(t);
    return place !== undefined && places.has(place);
  });
}

/**
 * createReader runs one read per key at a time. A request that lands while a
 * read is in flight runs once more after it, however many arrive meanwhile, so
 * a slow reply is applied rather than superseded. `read` must settle, not throw.
 */
export function createReader(read: (key: string) => Promise<void>): (key: string) => void {
  const busy = new Set<string>();
  const again = new Set<string>();
  const run = (key: string): void => {
    if (busy.has(key)) {
      again.add(key);
      return;
    }
    busy.add(key);
    const done = () => {
      busy.delete(key);
      if (again.delete(key)) run(key);
    };
    read(key).then(done, done);
  };
  return run;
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
      r.lines = trimLines(pushLiveLine(r.lines, chunk));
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
      r.lines = trimLines([...entries, ...fresh].reduce<LiveLine[]>(pushLiveLine, []));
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
