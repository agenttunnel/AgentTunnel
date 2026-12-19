import { supportsThinking, thinkingLevels } from "./ThinkingPicker";
import {
  DEFAULT_MAX_LOOPS,
  DEFAULT_OPTIONS,
  kindLabel,
  setEdgeMaxLoops,
  setEdgeWhen,
  slugify,
  uniqueKey,
  type LeadRuntime,
  type WfNode,
  type WfOption,
  type Workflow,
} from "../lib/workflow";

/** WorkflowInspector edits the selected node. Every change goes back up whole,
 * so the page owns the workflow and saves it. */
export function WorkflowInspector({
  workflow,
  node,
  harnesses,
  models,
  onChange,
  onDelete,
  onOpenThread,
}: {
  workflow: Workflow;
  node: WfNode;
  harnesses: string[];
  models: Record<string, string[]>;
  onChange: (next: Workflow) => void;
  onDelete: () => void;
  onOpenThread: (threadId: string) => void;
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
        <strong>{kindLabel(node.kind)}</strong>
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

      {node.kind === "autopilot" && <DecisionFields node={node} patch={patch} />}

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
                    {harness && !harnesses.includes(harness) && (
                      // Visibility without selection: a saved pin to a since-
                      // disabled harness stays labelled (and the select keeps
                      // its value), but it cannot be re-pinned — switch away
                      // and it is gone, like the picker's rail.
                      <option key={harness} value={harness} disabled>
                        {harness} (disabled)
                      </option>
                    )}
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
          {node.source.type === "deliverable" && node.source.threadId?.trim() && (
            <button type="button" className="ghost sm" onClick={() => onOpenThread(node.source!.threadId!.trim())}>
              Open thread
            </button>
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

      {node.kind !== "prompt" && node.kind !== "context" && node.kind !== "human" && node.kind !== "autopilot" && (
        <label className="wf-field">
          <span>{node.kind === "output" ? "Output instructions" : "Instructions"}</span>
          <textarea rows={3} value={node.instructions ?? ""} onChange={(e) => patch({ instructions: e.target.value })} />
        </label>
      )}
    </aside>
  );
}

/** DecisionFields edit an autopilot decision: the rule it decides by and the
 * answers it may give. No answers of its own means continue or stop. */
function DecisionFields({ node, patch }: { node: WfNode; patch: (p: Partial<WfNode>) => void }) {
  const custom = (node.options?.length ?? 0) > 0;
  const options = custom ? (node.options as WfOption[]) : DEFAULT_OPTIONS;
  const setOption = (i: number, p: Partial<WfOption>) =>
    patch({ options: options.map((o, j) => (j === i ? { ...o, ...p } : o)) });
  return (
    <>
      <label className="wf-field">
        <span>Decide by</span>
        <textarea
          rows={3}
          maxLength={600}
          value={node.criteria ?? ""}
          placeholder="Continue only if the review found no security issues"
          onChange={(e) => patch({ criteria: e.target.value })}
        />
      </label>
      <label className="wf-check">
        <input
          type="checkbox"
          checked={custom}
          onChange={(e) =>
            patch({ options: e.target.checked ? [{ name: "ship", meaning: "" }, { name: "fix", meaning: "" }] : undefined })
          }
        />
        Choose between my own options
      </label>
      {custom ? (
        <div className="wf-field">
          <span>Options</span>
          {options.map((o, i) => (
            <div className="wf-runtime" key={i}>
              <input
                aria-label="Option name"
                value={o.name}
                maxLength={40}
                onChange={(e) => setOption(i, { name: slugify(e.target.value) })}
              />
              <input
                aria-label="What it means"
                value={o.meaning ?? ""}
                placeholder="When to choose it"
                maxLength={200}
                onChange={(e) => setOption(i, { meaning: e.target.value })}
              />
              <button disabled={options.length <= 2} onClick={() => patch({ options: options.filter((_, j) => j !== i) })}>
                Remove
              </button>
            </div>
          ))}
          <button onClick={() => patch({ options: [...options, { name: `option-${options.length + 1}` }] })}>Add option</button>
        </div>
      ) : (
        <p className="wf-hint">Autopilot answers continue or stop. Stop skips everything after this node.</p>
      )}
      <p className="wf-hint">
        Branch on the answer with an arrow condition like <code>{`${node.key}.verdict == "${options[0]?.name ?? "continue"}"`}</code>.
        Uses the decision server set in Settings → Autopilot; when it cannot answer, the run waits for you.
      </p>
    </>
  );
}

/** EdgeInspector edits one arrow's condition, and a loop arrow's cap. The server parses the condition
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
  const srcKey = workflow.nodes.find((x) => x.id === edge.from)?.key ?? edge.from;
  return (
    <aside className="wf-inspector" aria-label="Arrow inspector">
      <div className="wf-insp-head">
        <strong>{edge.revise ? "Revise arrow" : edge.loop ? "Loop arrow" : "Arrow"}</strong>
        <button className="wf-del" onClick={onDelete}>
          Remove
        </button>
      </div>
      <p className="wf-hint">
        {label(edge.from)} → {label(edge.to)}
      </p>
      {edge.loop && (
        <label className="wf-field">
          <span>Most loops</span>
          <input
            type="number"
            min={1}
            max={20}
            value={edge.maxLoops ?? ""}
            placeholder={String(DEFAULT_MAX_LOOPS)}
            onChange={(e) =>
              onChange(
                setEdgeMaxLoops(
                  workflow,
                  index,
                  e.target.value === "" ? undefined : Math.max(1, Math.min(20, Number(e.target.value) || 0)),
                ),
              )
            }
          />
        </label>
      )}
      {!edge.revise && (
        <label className="wf-field">
          <span>{edge.loop ? "While (optional)" : "When (optional)"}</span>
          <input
            value={edge.when ?? ""}
            placeholder={edge.loop ? `${srcKey}.loops < 2` : 'design.risk == "high"'}
            maxLength={200}
            onChange={(e) => onChange(setEdgeWhen(workflow, index, e.target.value))}
          />
        </label>
      )}
      <p className="wf-hint">
        Reads a stage&apos;s reported values as <code>key.name</code>, or <code>input.name</code> and <code>task</code>.
        {edge.loop ? (
          <>
            {" "}The loop goes back while the condition holds; empty means always, or for an autopilot, unless it answers stop.{" "}
            <code>{`${srcKey}.loops`}</code> counts the passes so far. At the cap the run waits for you.
          </>
        ) : (
          " The arrow is taken only when the condition holds."
        )}
      </p>
      {error && <p className="wf-error" role="alert">{error}</p>}
    </aside>
  );
}
