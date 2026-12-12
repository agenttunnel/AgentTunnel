// The thread-setup actions: every handler that reconfigures the open thread
// for its next turn — mode toggles, runtimes, leads, scheduling — moved whole
// from App so their shared shape reads in one place. Each is an RPC to the
// daemon plus refresh, undo history, and the settled-value map that makes a
// quick repeat click undo to what the daemon actually had.
//
// The undo history (history.record, callDaemon) and error surface stay with
// App; this hook owns only the settled map, which nothing else reads.

import { useCallback, useRef, useState, type RefObject } from "react";
import type { LeadRuntimeView, ThreadState, ThreadSummary } from "../lib/appTypes";
import type { Rpc } from "../lib/rpc";
import type { HistoryEntry } from "../lib/history";

export type ThreadSetupActionsDeps = {
  rpcRef: RefObject<Rpc | null>;
  activeId: string | null;
  thread: ThreadState | null;
  threads: ThreadSummary[];
  /** Re-reads a thread after a change lands. */
  refresh: (id: string) => Promise<void>;
  setError: (message: string | null, threadId?: string | null) => void;
  /** history.record: undo and redo for a reversible change. */
  record: (entry: HistoryEntry) => void;
  /** RPC for a history step, reading the live connection. */
  callDaemon: (method: string, params: unknown) => Promise<void>;
};

const errText = (e: unknown): string => (e instanceof Error ? e.message : String(e));

export function useThreadSetupActions(deps: ThreadSetupActionsDeps) {
  const { rpcRef, activeId, thread, threads, refresh, setError, record, callDaemon } = deps;

  /** Adds a change to one thread's setting: undo restores `before`, redo
   * reapplies `after`, both through the same RPC. */
  const recordSetting = (label: string, method: string, threadId: string, before: object, after: object) =>
    record({
      label,
      threadIds: [threadId],
      undo: () => callDaemon(method, { threadId, ...before }),
      redo: () => callDaemon(method, { threadId, ...after }),
    });

  /** The last value this window wrote for each thread setting. A quick repeat
   * click reads it before the rendered thread catches up, so undo returns to
   * the value the daemon actually had. The rendered value is the fallback. */
  const settled = useRef(new Map<string, unknown>());
  const settledValue = <T,>(threadId: string, field: string, shown: T): T => {
    const key = `${threadId}\u0000${field}`;
    return settled.current.has(key) ? (settled.current.get(key) as T) : shown;
  };
  const settle = (threadId: string, field: string, value: unknown) => {
    settled.current.set(`${threadId}\u0000${field}`, value);
  };

  const toggle = async (field: "autoMode" | "peerMailbox" | "ralph", value: boolean) => {
    const rpc = rpcRef.current;
    if (!rpc || !activeId) return;
    const threadId = activeId;
    const method = { autoMode: "thread.setAutoMode", peerMailbox: "thread.setPeerMailbox", ralph: "thread.setRalph" }[field];
    // Callers flip the current value, so the previous one is its negation.
    const before = settledValue(threadId, field, !value);
    await rpc.call(method, { threadId, enabled: value });
    settle(threadId, field, value);
    const name = { autoMode: "auto mode", peerMailbox: "peer messages", ralph: "ralph loop" }[field];
    if (before !== value) {
      record({
        label: `${name} ${value ? "on" : "off"}`,
        threadIds: [threadId],
        undo: () => callDaemon(method, { threadId, enabled: before }),
        redo: () => callDaemon(method, { threadId, enabled: value }),
      });
    }
    refresh(activeId).catch(() => undefined);
  };

  /** Replaces the active thread's auto-mode allowlist; empty inherits the
   * environment's approved models. */
  const setAutoApprovedModels = async (models: Record<string, string[]>) => {
    const rpc = rpcRef.current;
    if (!rpc || !activeId) return;
    const threadId = activeId;
    const shown = thread?.id === threadId ? (thread.autoApprovedModels ?? {}) : null;
    const before = settledValue<Record<string, string[]> | null>(threadId, "autoApprovedModels", shown);
    try {
      await rpc.call("thread.setAutoApprovedModels", { threadId, models });
      settle(threadId, "autoApprovedModels", models);
      if (before) recordSetting("auto-approved models", "thread.setAutoApprovedModels", threadId, { models: before }, { models });
    } catch (e) {
      setError(errText(e));
    }
    refresh(activeId).catch(() => undefined);
  };

  /** Sets how often a running turn reports workflow status; 0 turns it off. */
  const setStatusPeriod = async (seconds: number) => {
    const rpc = rpcRef.current;
    if (!rpc || !activeId) return;
    const threadId = activeId;
    const shown = thread?.id === threadId ? (thread.statusPeriodSeconds ?? 0) : null;
    const before = settledValue<number | null>(threadId, "statusPeriod", shown);
    try {
      await rpc.call("thread.setStatusPeriod", { threadId, seconds });
      settle(threadId, "statusPeriod", seconds);
      if (before !== null) recordSetting("status period", "thread.setStatusPeriod", threadId, { seconds: before }, { seconds });
    } catch (e) {
      setError(errText(e));
    }
    refresh(activeId).catch(() => undefined);
  };

  const [addingLead, setAddingLead] = useState(false);

  /** Schedules the active thread: it starts once every listed thread finishes. */
  const scheduleThread = useCallback(
    async (dependsOn: string[], prompt: string) => {
      const rpc = rpcRef.current;
      if (!rpc || !activeId) return;
      const threadId = activeId;
      await rpc.call("thread.schedule", { threadId, dependsOn, prompt });
      record({
        label: "schedule",
        threadIds: [threadId],
        undo: () => callDaemon("thread.unschedule", { threadId }),
        redo: () => callDaemon("thread.schedule", { threadId, dependsOn, prompt }),
      });
      refresh(threadId).catch(() => undefined);
    },
    [activeId, refresh, record, rpcRef, callDaemon],
  );

  /** Cancels the active thread's schedule, back to a plain thread. */
  const unscheduleThread = useCallback(async () => {
    const rpc = rpcRef.current;
    if (!rpc || !activeId) return;
    const threadId = activeId;
    const waiting = threads.find((t) => t.id === threadId)?.waiting;
    await rpc.call("thread.unschedule", { threadId });
    if (waiting) {
      record({
        label: "cancel schedule",
        threadIds: [threadId],
        undo: () => callDaemon("thread.schedule", { threadId, dependsOn: waiting.dependsOn, prompt: waiting.prompt }),
        redo: () => callDaemon("thread.unschedule", { threadId }),
      });
    }
    refresh(activeId).catch(() => undefined);
  }, [activeId, refresh, threads, record, rpcRef, callDaemon]);

  /** Grows the lead team by one from the next turn on. */
  const addLead = async (count: number) => {
    const rpc = rpcRef.current;
    if (!rpc || !activeId || addingLead) return;
    setAddingLead(true);
    const before = thread?.id === activeId ? Math.max(thread.leads ?? 1, 1) : null;
    try {
      await rpc.call("thread.setLeads", { threadId: activeId, count });
      if (before !== null) recordSetting("lead count", "thread.setLeads", activeId, { count: before }, { count });
    } catch (e) {
      setError(errText(e));
    } finally {
      setAddingLead(false);
    }
    refresh(activeId).catch(() => undefined);
  };

  /** Sets one lead's runtime override from the next turn on. */
  const setLeadRuntime = async (index: number, rt: LeadRuntimeView) => {
    const rpc = rpcRef.current;
    if (!rpc || !activeId) return;
    const runtime = (r?: LeadRuntimeView | null) => ({
      harness: r?.harness ?? "",
      model: r?.model ?? "",
      variant: r?.variant ?? "",
    });
    const before = thread?.id === activeId ? runtime(thread.leadRuntimes?.[index]) : null;
    try {
      await rpc.call("thread.setLeadRuntime", { threadId: activeId, index, ...runtime(rt) });
      if (before) {
        recordSetting("lead runtime", "thread.setLeadRuntime", activeId, { index, ...before }, { index, ...runtime(rt) });
      }
    } catch (e) {
      setError(errText(e));
    }
    refresh(activeId).catch(() => undefined);
  };

  /** Turns solo mode on (a non-empty harness) or off (an empty harness);
   * from the next turn the thread runs one agent with no orchestrator team. */
  const setSolo = async (rt: LeadRuntimeView | null) => {
    const rpc = rpcRef.current;
    if (!rpc || !activeId) return;
    const runtime = (r?: LeadRuntimeView | null) => ({
      harness: r?.harness ?? "",
      model: r?.model ?? "",
      variant: r?.variant ?? "",
    });
    const before = thread?.id === activeId ? runtime(thread.soloRuntime) : null;
    try {
      await rpc.call("thread.setSolo", { threadId: activeId, ...runtime(rt) });
      if (before) recordSetting(rt ? "solo mode" : "solo mode off", "thread.setSolo", activeId, before, runtime(rt));
    } catch (e) {
      setError(errText(e));
    }
    refresh(activeId).catch(() => undefined);
  };

  /** Turns design mode on (a non-empty harness) or off (an empty harness);
   * from the next turn one designer draws the system and changes nothing.
   * Same flat params as thread.setSolo. */
  const setDesign = async (rt: LeadRuntimeView | null) => {
    const rpc = rpcRef.current;
    if (!rpc || !activeId) return;
    const runtime = (r?: LeadRuntimeView | null) => ({
      harness: r?.harness ?? "",
      model: r?.model ?? "",
      variant: r?.variant ?? "",
    });
    const before = thread?.id === activeId ? runtime(thread.designRuntime) : null;
    try {
      await rpc.call("thread.setDesign", { threadId: activeId, ...runtime(rt) });
      if (before) recordSetting(rt ? "design mode" : "design mode off", "thread.setDesign", activeId, before, runtime(rt));
    } catch (e) {
      setError(errText(e));
    }
    refresh(activeId).catch(() => undefined);
  };

  /** Turns the PR interview on or off, and sets how many reviewers read the
   * change first (omitted keeps the current count). It needs solo mode, and
   * ending solo mode ends it. */
  const setInterview = async (enabled: boolean, agents?: number) => {
    const rpc = rpcRef.current;
    if (!rpc || !activeId) return;
    const threadId = activeId;
    const shown = thread?.id === threadId ? !!thread.interview : null;
    const before = settledValue<boolean | null>(threadId, "interview", shown);
    try {
      const args = { threadId, enabled, ...(agents === undefined ? {} : { agents }) };
      await rpc.call("thread.setInterview", args);
      settle(threadId, "interview", enabled);
      if (before !== null && before !== enabled) {
        record({
          label: enabled ? "interview on" : "interview off",
          threadIds: [threadId],
          undo: () => callDaemon("thread.setInterview", { threadId, enabled: before }),
          redo: () => callDaemon("thread.setInterview", args),
        });
      }
    } catch (e) {
      setError(errText(e));
    }
    refresh(activeId).catch(() => undefined);
  };

  /** Turns plan mode on (a non-empty panel) or off (null); from the next turn
   * the thread's planners draft a plan and change nothing. */
  const setPlan = async (rts: LeadRuntimeView[] | null) => {
    const rpc = rpcRef.current;
    if (!rpc || !activeId) return;
    const threadId = activeId;
    const planParams = (list: LeadRuntimeView[] | null) => ({
      threadId,
      runtimes: (list ?? []).map((rt) => ({ harness: rt.harness ?? "", model: rt.model ?? "", variant: rt.variant ?? "" })),
    });
    const shown = thread?.id === threadId ? (thread.planRuntimes ?? []) : null;
    const before = settledValue<LeadRuntimeView[] | null>(threadId, "planRuntimes", shown);
    try {
      await rpc.call("thread.setPlan", planParams(rts));
      settle(threadId, "planRuntimes", rts ?? []);
      if (before !== null) {
        record({
          label: rts ? "plan mode" : "plan mode off",
          threadIds: [threadId],
          undo: () => callDaemon("thread.setPlan", planParams(before)),
          redo: () => callDaemon("thread.setPlan", planParams(rts)),
        });
      }
    } catch (e) {
      setError(errText(e));
    }
    refresh(activeId).catch(() => undefined);
  };

  return {
    toggle,
    setAutoApprovedModels,
    setStatusPeriod,
    scheduleThread,
    unscheduleThread,
    addLead,
    addingLead,
    setLeadRuntime,
    setSolo,
    setDesign,
    setInterview,
    setPlan,
  };
}
