import { useCallback, useEffect, useMemo, useState } from "react";
import type { Rpc } from "../lib/rpc";
import { type WfNode, type WorkflowRun } from "../lib/workflow";
import { WorkflowCanvas } from "./WorkflowCanvas";

/** RELOAD_DEBOUNCE_MS coalesces a burst of change notices into one reload. */
const RELOAD_DEBOUNCE_MS = 120;

/** notifications calls onChange for every workflow.changed notice about runId, or for all runs when runId is null. */
function onRunChange(rpc: Rpc, runId: string | null, onChange: () => void): () => void {
  let timer: number | undefined;
  const off = rpc.onNotification(({ method, params }) => {
    if (method !== "workflow.changed") return;
    if (runId !== null && (params as { runId?: string } | null)?.runId !== runId) return;
    window.clearTimeout(timer);
    timer = window.setTimeout(onChange, RELOAD_DEBOUNCE_MS);
  });
  return () => {
    off();
    window.clearTimeout(timer);
  };
}

/** useActiveRuns lists the runs in flight, refreshed on every workflow.changed.
 * The whole app reads this one list — the nav badge, every thread row and the
 * open thread's run view — so a burst of changes costs one workflow.runs call. */
export function useActiveRuns(rpc: Rpc | null, enabled: boolean): WorkflowRun[] {
  const [runs, setRuns] = useState<WorkflowRun[]>([]);
  useEffect(() => {
    if (!rpc || !enabled) {
      setRuns([]);
      return;
    }
    let live = true;
    const load = () =>
      rpc
        .call<WorkflowRun[]>("workflow.runs", { active: true })
        .then((rs) => live && setRuns(rs))
        .catch(() => undefined);
    void load();
    const off = onRunChange(rpc, null, load);
    return () => {
      live = false;
      off();
    };
  }, [rpc, enabled]);
  return runs;
}

/** candidatesOf lists the keys a compare node can pick: the implement and compare
 * nodes that feed it directly. */
function candidatesOf(run: WorkflowRun, node: WfNode): WfNode[] {
  const ids = run.def.edges.filter((e) => !e.revise && e.to === node.id).map((e) => e.from);
  return run.def.nodes.filter((n) => ids.includes(n.id) && (n.kind === "implement" || n.kind === "compare"));
}

/** AskEntry is one answered question, newest first in the view. */
type AskEntry = { q: string; a: string };

/**
 * WorkflowAsk puts a question to the run's orchestrator over workflow.ask: the
 * monitor agent that answers from the live run while it keeps moving. The
 * server keeps the follow-up memory per run, so a question asked here reads
 * what was asked and answered before.
 */
function WorkflowAsk({ rpc, runId, active }: { rpc: Rpc | null; runId: string; active: boolean }) {
  const [question, setQuestion] = useState("");
  const [entries, setEntries] = useState<AskEntry[]>([]);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);

  const ask = async () => {
    if (!rpc || busy || question.trim() === "") return;
    const text = question;
    setBusy(true);
    setError(null);
    try {
      const res = await rpc.call<{ answer: string }>("workflow.ask", { runId, question: text });
      setEntries((prev) => [{ q: text, a: res.answer }, ...prev]);
      setQuestion("");
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e));
    } finally {
      setBusy(false);
    }
  };

  return (
    <div className="wf-ask">
      <div className="wf-ask-bar">
        <input
          className="wf-ask-q"
          value={question}
          placeholder={active ? "Ask the run's orchestrator…" : "Ask about this run…"}
          onChange={(e) => setQuestion(e.target.value)}
          onKeyDown={(e) => {
            if (e.key === "Enter") void ask();
          }}
          disabled={!rpc}
        />
        <button disabled={!rpc || busy || question.trim() === ""} onClick={() => void ask()}>
          {busy ? "Asking…" : "Ask"}
        </button>
      </div>
      {error && <p className="wf-error">{error}</p>}
      {entries.map((entry, i) => (
        <div className="wf-ask-x" key={i}>
          <p className="hint">{entry.q}</p>
          <p>{entry.a}</p>
        </div>
      ))}
    </div>
  );
}

/**
 * WorkflowRunView shows one run on the canvas, read-only, with each node's
 * status. The selected node's panel carries what a person can do there:
 * approve or revise a gate, pick a compare winner, retry a failure, open the
 * node's thread, or stop the run. It reloads on every workflow.changed for it.
 */
export function WorkflowRunView({
  rpc,
  runId,
  onOpenThread,
}: {
  rpc: Rpc | null;
  runId: string;
  onOpenThread: (threadId: string) => void;
}) {
  const [run, setRun] = useState<WorkflowRun | null>(null);
  const [selected, setSelected] = useState<string | null>(null);
  const [note, setNote] = useState("");
  const [error, setError] = useState<string | null>(null);

  const load = useCallback(async () => {
    if (!rpc) return;
    try {
      setRun(await rpc.call<WorkflowRun>("workflow.runGet", { runId }));
      setError(null);
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e));
    }
  }, [rpc, runId]);

  useEffect(() => {
    void load();
    if (!rpc) return;
    return onRunChange(rpc, runId, () => void load());
  }, [rpc, runId, load]);

  const act = async (method: string, params: Record<string, unknown>) => {
    if (!rpc) return;
    try {
      setRun(await rpc.call<WorkflowRun>(method, { runId, ...params }));
      setNote("");
      setError(null);
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e));
    }
  };

  const node = useMemo(() => run?.def.nodes.find((n) => n.id === selected) ?? null, [run, selected]);
  if (run === null) {
    return <p className="hint">{error ?? "Loading run…"}</p>;
  }
  const sel = node ? run.nodes[node.id] : undefined;
  const active = run.status === "active";

  return (
    <div className="wf-run">
      <header className="wf-head">
        <strong>{run.def.name}</strong>
        <span className="hint">
          {run.status} · {new Date(run.startedAt).toLocaleString()}
        </span>
        {active && (
          <button className="wf-del" onClick={() => act("workflow.stop", {})}>
            Stop run
          </button>
        )}
      </header>
      <p className="hint">Task: {run.task}</p>
      <WorkflowAsk rpc={rpc} runId={runId} active={active} />
      <div className="wf-body wf-body-run">
        <WorkflowCanvas
          workflow={run.def}
          selectedId={selected}
          onSelect={setSelected}
          onChange={() => undefined}
          runStatus={run.nodes}
          readOnly
          error={error}
        />
        <aside className="wf-inspector" aria-label="Run node">
          {node === null || sel === undefined ? (
            <p className="hint">Select a node to see its status and act on it.</p>
          ) : (
            <>
              <div className="wf-insp-head">
                <strong>{node.label || node.key}</strong>
                <span>{sel.status}</span>
              </div>
              {sel.note && <p className="hint">{sel.note}</p>}
              {sel.loops ? <p className="hint">Revise passes: {sel.loops}</p> : null}
              {sel.verdict && <p className="hint">Verdict: {sel.verdict}</p>}
              {sel.winner && <p className="hint">Winner: {sel.winner}</p>}
              {sel.vars && Object.keys(sel.vars).length > 0 && (
                <dl className="wf-vars">
                  {Object.entries(sel.vars).map(([k, v]) => (
                    <div key={k}>
                      <dt>{k}</dt>
                      <dd>{v}</dd>
                    </div>
                  ))}
                </dl>
              )}
              {sel.threadId && (
                <button onClick={() => onOpenThread(sel.threadId as string)}>Open thread</button>
              )}
              {active && sel.status === "waiting" && (node.kind === "human" || node.kind === "review") && (
                <div className="wf-actions">
                  <button onClick={() => act("workflow.decide", { nodeId: node.id, action: "approve" })}>Approve</button>
                  <textarea
                    rows={3}
                    placeholder="What should change?"
                    value={note}
                    onChange={(e) => setNote(e.target.value)}
                  />
                  <button
                    disabled={note.trim() === ""}
                    onClick={() => act("workflow.decide", { nodeId: node.id, action: "revise", text: note })}
                  >
                    Revise
                  </button>
                </div>
              )}
              {active && sel.status === "waiting" && node.kind === "compare" && (
                <div className="wf-actions">
                  <span className="hint">Pick the winner:</span>
                  {candidatesOf(run, node).map((c) => (
                    <button key={c.id} onClick={() => act("workflow.decide", { nodeId: node.id, action: "pick", text: c.key })}>
                      {c.label || c.key}
                    </button>
                  ))}
                </div>
              )}
              {active && sel.status === "failed" && (
                <div className="wf-actions">
                  <button onClick={() => act("workflow.decide", { nodeId: node.id, action: "retry" })}>Retry</button>
                </div>
              )}
            </>
          )}
        </aside>
      </div>
    </div>
  );
}
