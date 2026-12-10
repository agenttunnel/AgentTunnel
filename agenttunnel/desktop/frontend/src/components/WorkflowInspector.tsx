import { supportsThinking, thinkingLevels } from "./ThinkingPicker";
import { DEFAULT_MAX_LOOPS, loopTargets, reviseEdge, setEdgeWhen, setLoop, slugify, uniqueKey, type LeadRuntime, type WfNode, type Workflow } from "../lib/workflow";

/** WorkflowInspector edits the selected node. Every change goes back up whole,
 * so the page owns the workflow and saves it. */
export function WorkflowInspector({
  workflow,
  node,
  harnesses,
  models,
  onChange,
  onDelete,
}: {
  workflow: Workflow;
  node: WfNode;
  harnesses: string[];
  models: Record<string, string[]>;
  onChange: (next: Workflow) => void;
  onDelete: () => void;
}) {
  const patch = (p: Partial<WfNode>) =>
    onChange({ ...workflow, nodes: workflow.nodes.map((n) => (n.id === node.id ? { ...n, ...p } : n)) });

  const setKey = (raw: string) => {
    const others = workflow.nodes.filter((n) => n.id !== node.id);
    const wanted = slugify(raw);
    const key = others.some((n) => n.key === wanted) || wanted === "task" || wanted === "input"
      ? uniqueKey({ ...workflow, nodes: others }, wanted)
      : wanted;
    patch({ key });
  };

  const runtimes = node.runtimes ?? [];
  const setRuntimes = (next: LeadRuntime[]) => patch({ runtimes: next });
  const planPanel = node.kind === "plan" || (node.kind === "implement" && node.team);
  const stage =
    node.kind === "design" || node.kind === "plan" || node.kind === "implement" || node.kind === "review" || node.kind === "compare";

  return (
    <aside className="wf-inspector" aria-label="Node inspector">
      <div className="wf-insp-head">
        <strong>{node.kind}</strong>
        <button className="wf-del" onClick={onDelete} disabled={node.kind === "prompt"}>
          Remove
        </button>
      </div>

      <label className="wf-field">
        <span>Label</span>
        <input value={node.label ?? ""} onChange={(e) => patch({ label: e.target.value })} maxLength={80} />
      </label>
      <label className="wf-field">
        <span>Key</span>
        <input value={node.key} onChange={(e) => setKey(e.target.value)} maxLength={40} />
      </label>

      {node.kind === "prompt" && (
        <label className="wf-field">
          <span>Prompt (use {"{{task}}"})</span>
          <textarea rows={4} value={node.prompt ?? ""} onChange={(e) => patch({ prompt: e.target.value })} />
        </label>
      )}

      {node.kind === "compare" && (
        <>
          <label className="wf-field">
            <span>Mode</span>
            <select value={node.mode ?? "pick"} onChange={(e) => patch({ mode: e.target.value as "pick" | "merge" })}>
              <option value="pick">Pick one candidate</option>
              <option value="merge">Merge the candidates into one branch</option>
            </select>
          </label>
          <label className="wf-field">
            <span>Criteria</span>
            <textarea
              rows={2}
              maxLength={400}
              value={node.criteria ?? ""}
              placeholder="What the winner must do best"
              onChange={(e) => patch({ criteria: e.target.value })}
            />
          </label>
        </>
      )}

      {stage && (
        <>
          <div className="wf-field">
            <span>{planPanel ? "Panel" : "Harness and model"}</span>
            {(planPanel ? runtimes : [runtimes[0] ?? {}]).map((rt, i) => {
              const harness = rt.harness ?? "";
              const known = models[harness] ?? [];
              const setRt = (p: Partial<LeadRuntime>) =>
                setRuntimes(
                  planPanel || runtimes.length > 0
                    ? runtimes.map((r, j) => (j === i ? { ...r, ...p } : r))
                    : [{ ...p }],
                );
              return (
                <div className="wf-runtime" key={i}>
                  <select
                    aria-label="Harness"
                    value={harness}
                    onChange={(e) =>
                      e.target.value || planPanel
                        ? setRt({ harness: e.target.value, model: "", variant: "" })
                        : setRuntimes([])
                    }
                  >
                    <option value="">{planPanel ? "Choose a harness" : "Role default"}</option>
                    {harnesses.map((h) => (
                      <option key={h} value={h}>
                        {h}
                      </option>
                    ))}
                  </select>
                  {known.length > 0 ? (
                    <select aria-label="Model" disabled={!harness} value={rt.model ?? ""} onChange={(e) => setRt({ model: e.target.value })}>
                      <option value="">Default model</option>
                      {rt.model && !known.includes(rt.model) && <option value={rt.model}>{rt.model}</option>}
                      {known.map((m) => (
                        <option key={m} value={m}>
                          {m}
                        </option>
                      ))}
                    </select>
                  ) : (
                    <input
                      aria-label="Model"
                      disabled={!harness}
                      value={rt.model ?? ""}
                      placeholder="Default model"
                      onChange={(e) => setRt({ model: e.target.value })}
                    />
                  )}
                  {supportsThinking(harness) && (
                    <select aria-label="Thinking level" value={rt.variant ?? ""} onChange={(e) => setRt({ variant: e.target.value })}>
                      <option value="">Default thinking</option>
                      {thinkingLevels(harness, rt.variant ?? "").map((l) => (
                        <option key={l} value={l}>
                          {l}
                        </option>
                      ))}
                    </select>
                  )}
                  {planPanel && <button onClick={() => setRuntimes(runtimes.filter((_, j) => j !== i))}>Remove</button>}
                </div>
              );
            })}
            {planPanel && (
              <button onClick={() => setRuntimes([...runtimes, { harness: harnesses[0] ?? "" }])}>
                {runtimes.length === 0 ? "Pick a harness" : "Add to panel"}
              </button>
            )}
          </div>
        </>
      )}

      {node.kind === "implement" && (
        <label className="wf-check">
          <input type="checkbox" checked={!!node.team} onChange={(e) => patch({ team: e.target.checked })} />
          Run as a team of orchestrated leads
        </label>
      )}

      {(node.kind === "review" || node.kind === "human") && (
        <>
          <label className="wf-field">
            <span>When changes are asked for, loop back to</span>
            <select
              value={reviseEdge(workflow, node.id)?.to ?? ""}
              onChange={(e) => onChange(setLoop(workflow, node.id, e.target.value))}
            >
              <option value="">No loop (the run pauses for you)</option>
              {loopTargets(workflow, node.id).map((n) => (
                <option key={n.id} value={n.id}>
                  {n.label || n.key}
                </option>
              ))}
            </select>
          </label>
          {node.kind === "review" && reviseEdge(workflow, node.id) && (
            <label className="wf-field">
              <span>Most passes before it pauses for you</span>
              <input
                type="number"
                min={1}
                max={10}
                value={node.maxLoops || DEFAULT_MAX_LOOPS}
                onChange={(e) => patch({ maxLoops: Math.max(1, Math.min(10, Number(e.target.value) || 1)) })}
              />
            </label>
          )}
        </>
      )}

      {node.kind === "context" && node.source && (
        <>
          <label className="wf-field">
            <span>Source</span>
            <select
              value={node.source.type}
              onChange={(e) => patch({ source: { type: e.target.value as "url", ref: "" } })}
            >
              <option value="knowledge">Knowledge card</option>
              <option value="deliverable">Deliverable</option>
              <option value="file">Workdir file or folder</option>
              <option value="url">URL</option>
              <option value="repo">Repo (URL or local path)</option>
            </select>
          </label>
          <label className="wf-field">
            <span>{node.source.type === "knowledge" ? "Card id" : node.source.type === "deliverable" ? "Thread id" : "Reference"}</span>
            <input
              value={node.source.type === "deliverable" ? node.source.threadId ?? "" : node.source.ref ?? ""}
              onChange={(e) =>
                patch({
                  source:
                    node.source?.type === "deliverable"
                      ? { ...node.source, threadId: e.target.value }
                      : { ...node.source!, ref: e.target.value },
                })
              }
            />
          </label>
          {node.source.type === "deliverable" && (
            <label className="wf-field">
              <span>File in that thread's deliverables</span>
              <input value={node.source.ref ?? ""} onChange={(e) => patch({ source: { ...node.source!, ref: e.target.value } })} />
            </label>
          )}
        </>
      )}

      {node.kind === "output" && (
        <label className="wf-field">
          <span>Format</span>
          <select value={node.format ?? "markdown"} onChange={(e) => patch({ format: e.target.value as "html" | "markdown" })}>
            <option value="markdown">Markdown</option>
            <option value="html">HTML</option>
          </select>
        </label>
      )}

      {node.kind !== "prompt" && node.kind !== "context" && node.kind !== "human" && (
        <label className="wf-field">
          <span>{node.kind === "output" ? "Output instructions" : "Instructions"}</span>
          <textarea rows={3} value={node.instructions ?? ""} onChange={(e) => patch({ instructions: e.target.value })} />
        </label>
      )}
    </aside>
  );
}

/** EdgeInspector edits one arrow's condition. The server parses the condition
 * and refuses the save with its reason, which the page shows as `error`. */
export function EdgeInspector({
  workflow,
  index,
  error,
  onChange,
  onDelete,
}: {
  workflow: Workflow;
  index: number;
  error?: string | null;
  onChange: (next: Workflow) => void;
  onDelete: () => void;
}) {
  const edge = workflow.edges[index];
  if (!edge) return null;
  const label = (id: string) => {
    const n = workflow.nodes.find((x) => x.id === id);
    return n ? n.label || n.key : id;
  };
  return (
    <aside className="wf-inspector" aria-label="Arrow inspector">
      <div className="wf-insp-head">
        <strong>{edge.revise ? "Revise arrow" : "Arrow"}</strong>
        <button className="wf-del" onClick={onDelete}>
          Remove
        </button>
      </div>
      <p className="wf-hint">
        {label(edge.from)} → {label(edge.to)}
      </p>
      {edge.revise && (
        <p className="wf-hint">
          A loop: when {label(edge.from)} asks for changes, the work goes back to {label(edge.to)} and everything after
          it runs again. Set the pass limit on {label(edge.from)}.
        </p>
      )}
      {!edge.revise && (
        <label className="wf-field">
          <span>When (optional)</span>
          <input
            value={edge.when ?? ""}
            placeholder='design.risk == "high"'
            maxLength={200}
            onChange={(e) => onChange(setEdgeWhen(workflow, index, e.target.value))}
          />
        </label>
      )}
      <p className="wf-hint">
        Reads a stage&apos;s reported values as <code>key.name</code>, or <code>input.name</code> and <code>task</code>.
        The arrow is taken only when the condition holds.
      </p>
      {error && <p className="wf-error" role="alert">{error}</p>}
    </aside>
  );
}
