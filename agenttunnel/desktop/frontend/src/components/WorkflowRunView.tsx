import { useCallback, useEffect, useMemo, useState } from "react";
import type { Rpc } from "../lib/rpc";
import { shortHash } from "../lib/artifacts";
import { decisionOptions, waitingActions, type WfNode, type Workflow, type WorkflowRun } from "../lib/workflow";
import { onWorkflowChange } from "../lib/workflowChanges";
import { ArtifactList } from "./ArtifactList";
import { WorkflowCanvas } from "./WorkflowCanvas";
import { EdgeInspector, WorkflowInspector } from "./WorkflowInspector";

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
    const off = onWorkflowChange(rpc, null, load);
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
  const ids = run.def.edges.filter((e) => !e.revise && !e.loop && e.to === node.id).map((e) => e.from);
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
 * WorkflowRunView shows one run on the canvas with each node's status. The
 * selected node's panel carries what a person can do there: approve or revise a
 * gate, pick a compare winner, retry a failure, open the node's thread, or stop
 * the run. "Edit steps" turns the canvas into an editor over the run's own copy
 * of the workflow; applying it sends workflow.runEdit, which keeps the steps
 * that have started and runs the new ones. It reloads on every workflow.changed
 * for it.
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
  // The edited copy of the run's workflow while "Edit steps" is open, else null.
  const [draft, setDraft] = useState<Workflow | null>(null);
  const [selectedEdge, setSelectedEdge] = useState<number | null>(null);
  const [harness, setHarness] = useState<{ all: string[]; models: Record<string, string[]> }>({ all: [], models: {} });
  // Artifacts are collapsed by default: the list re-verifies the whole run's ledger on each change, so it is mounted only while open.
  const [showArtifacts, setShowArtifacts] = useState(false);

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
    return onWorkflowChange(rpc, runId, () => void load());
  }, [rpc, runId, load]);

  const act = async (method: string, params: Record<string, unknown>): Promise<boolean> => {
    if (!rpc) return false;
    try {
      setRun(await rpc.call<WorkflowRun>(method, { runId, ...params }));
      setNote("");
      setError(null);
      return true;
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e));
      return false;
    }
  };

  const startEdit = () => {
    if (!run) return;
    setDraft(structuredClone(run.def));
    setSelectedEdge(null);
    setError(null);
    if (rpc && harness.all.length === 0) {
      rpc
        .call<{ all: string[]; models: Record<string, string[]> | null }>("harness.list")
        .then((h) => setHarness({ all: h.all ?? [], models: h.models ?? {} }))
        .catch(() => undefined);
    }
  };
  const endEdit = () => {
    setDraft(null);
    setSelectedEdge(null);
    setError(null);
  };
  const applyEdit = async () => {
    if (draft && (await act("workflow.runEdit", { def: draft }))) endEdit();
  };
  const pickNode = useCallback((id: string | null) => {
    setSelected(id);
    setSelectedEdge(null);
  }, []);

  const shown = draft ?? run?.def;
  const node = useMemo(() => shown?.nodes.find((n) => n.id === selected) ?? null, [shown, selected]);
  // A run that ends while it is being edited has nothing left to edit.
  useEffect(() => {
    if (run && run.status !== "active") setDraft(null);
  }, [run]);
  if (run === null || shown === undefined) {
    return <p className="hint">{error ?? "Loading run…"}</p>;
  }
  const sel = node ? run.nodes[node.id] : undefined;
  const active = run.status === "active";
  const started = (id: string) => {
    const s = run.nodes[id]?.status;
    return s !== undefined && s !== "pending";
  };
  const waits = node && sel ? waitingActions(node, sel) : { approve: false, pick: null };

  return (
    <div className="wf-run">
      <header className="wf-head">
        <strong>{run.def.name}</strong>
        <span className="hint">
          {run.status} · {new Date(run.startedAt).toLocaleString()}
        </span>
        {active && draft === null && <button onClick={startEdit}>Edit steps</button>}
        {draft !== null && (
          <>
            <button onClick={() => void applyEdit()}>Apply changes</button>
            <button onClick={endEdit}>Cancel</button>
          </>
        )}
        {active && draft === null && (
          <button className="wf-del" onClick={() => void act("workflow.stop", {})}>
            Stop run
          </button>
        )}
      </header>
      <p className="hint">
        {draft !== null ? "Steps that have started stay as they are; add, remove or rewire the rest." : `Task: ${run.task}`}
      </p>
      <WorkflowAsk rpc={rpc} runId={runId} active={active} />
      <div className="wf-body wf-body-run">
        <WorkflowCanvas
          workflow={shown}
          selectedId={selected}
          onSelect={pickNode}
          selectedEdge={selectedEdge}
          onSelectEdge={draft !== null ? setSelectedEdge : undefined}
          onChange={(next) => draft !== null && setDraft(next)}
          onError={setError}
          runStatus={run.nodes}
          readOnly={draft === null}
          error={error}
        />
        {draft !== null && selectedEdge !== null && draft.edges[selectedEdge] ? (
          <EdgeInspector
            workflow={draft}
            index={selectedEdge}
            onChange={setDraft}
            onDelete={() => {
              setDraft({ ...draft, edges: draft.edges.filter((_, i) => i !== selectedEdge) });
              setSelectedEdge(null);
            }}
          />
        ) : draft !== null && node !== null ? (
          <WorkflowInspector
            workflow={draft}
            node={node}
            harnesses={harness.all}
            models={harness.models}
            onChange={setDraft}
            onOpenThread={onOpenThread}
            onDelete={() => {
              if (started(node.id)) {
                setError(`${node.label || node.key} has already started; it can't be removed`);
                return;
              }
              setDraft({
                ...draft,
                nodes: draft.nodes.filter((n) => n.id !== node.id),
                edges: draft.edges.filter((e) => e.from !== node.id && e.to !== node.id),
              });
              setSelected(null);
            }}
          />
        ) : (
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
                {sel.artifactHash && <p className="hint">Artifact {shortHash(sel.artifactHash)}</p>}
                {sel.loops ? (
                  <p className="hint">
                    {run.def.edges.some((e) => e.loop && e.from === node.id) ? "Loop passes" : "Revise passes"}: {sel.loops}
                  </p>
                ) : null}
                {sel.verdict && (
                  <p className="hint">
                    {node.kind === "autopilot" ? "Decision" : "Verdict"}: {sel.verdict}
                  </p>
                )}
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
                {active && waits.approve && (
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
                {active && waits.pick === "compare" && (
                  <div className="wf-actions">
                    <span className="hint">Pick the winner:</span>
                    {candidatesOf(run, node).map((c) => (
                      <button key={c.id} onClick={() => act("workflow.decide", { nodeId: node.id, action: "pick", text: c.key })}>
                        {c.label || c.key}
                      </button>
                    ))}
                  </div>
                )}
                {active && waits.pick === "autopilot" && (
                  <div className="wf-actions">
                    <span className="hint">Decide in Autopilot&apos;s place:</span>
                    {decisionOptions(node).map((o) => (
                      <button key={o.name} onClick={() => act("workflow.decide", { nodeId: node.id, action: "pick", text: o.name })}>
                        {o.name}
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
            <button
              type="button"
              className="ghost sm"
              aria-expanded={showArtifacts}
              onClick={() => setShowArtifacts((v) => !v)}
            >
              {showArtifacts ? "Hide artifacts" : node ? "Artifacts for this stage" : "Artifacts and audit"}
            </button>
            {showArtifacts && (
              <ArtifactList rpc={rpc} scope={{ runId }} node={node?.key} onOpenThread={onOpenThread} />
            )}
          </aside>
        )}
      </div>
    </div>
  );
}
