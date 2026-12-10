import { setEdgeWhen, slugify, uniqueKey, type LeadRuntime, type WfNode, type Workflow } from "../lib/workflow";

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
            <span>{planPanel ? "Panel" : "Harness"}</span>
            {runtimes.map((rt, i) => (
              <div className="wf-runtime" key={i}>
                <select
                  value={rt.harness ?? ""}
                  onChange={(e) => setRuntimes(runtimes.map((r, j) => (j === i ? { ...r, harness: e.target.value, model: "" } : r)))}
                >
                  <option value="">Choose a harness</option>
                  {harnesses.map((h) => (
                    <option key={h} value={h}>
                      {h}
                    </option>
                  ))}
                </select>
                <select
                  value={rt.model ?? ""}
                  onChange={(e) => setRuntimes(runtimes.map((r, j) => (j === i ? { ...r, model: e.target.value } : r)))}
                >
                  <option value="">Default model</option>
                  {(models[rt.harness ?? ""] ?? []).map((m) => (
                    <option key={m} value={m}>
                      {m}
                    </option>
                  ))}
                </select>
                {(planPanel || runtimes.length > 1) && (
                  <button onClick={() => setRuntimes(runtimes.filter((_, j) => j !== i))}>Remove</button>
                )}
              </div>
            ))}
            {(planPanel || runtimes.length === 0) && (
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

      {node.kind === "review" && (
        <label className="wf-field">
          <span>Most revise passes</span>
          <input
            type="number"
            min={0}
            max={10}
            value={node.maxLoops ?? 3}
            onChange={(e) => patch({ maxLoops: Math.max(0, Math.min(10, Number(e.target.value) || 0)) })}
          />
        </label>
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
