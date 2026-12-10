import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import type { Rpc } from "../lib/rpc";
import { type Workflow, type WorkflowRun } from "../lib/workflow";
import type { DropdownOption } from "./Dropdown";
import { WorkflowCanvas } from "./WorkflowCanvas";
import { EdgeInspector, WorkflowInspector } from "./WorkflowInspector";
import { WorkflowRunView } from "./WorkflowRunView";
import { WorkflowSources } from "./WorkflowSources";

/** SAVE_DEBOUNCE_MS is how long the canvas waits after an edit before saving. */
const SAVE_DEBOUNCE_MS = 400;

/** An empty workflow: one prompt node, which every run starts from. */
export function blankWorkflow(): Workflow {
  return {
    name: "Untitled workflow",
    nodes: [{ id: "prompt", key: "prompt", kind: "prompt", label: "Task", x: 40, y: 80, prompt: "{{task}}" }],
    edges: [],
  };
}

type HarnessList = { all: string[]; models: Record<string, string[]> | null };

/**
 * WorkflowsPage lists the saved workflows and edits one on a canvas. Edits save
 * on a short debounce through workflow.save. The page is only shown while the
 * experimental workflows setting is on.
 */
export function WorkflowsPage({
  rpc,
  onOpenThread,
  projects,
  threads,
  openRunId,
}: {
  rpc: Rpc | null;
  onOpenThread: (threadId: string) => void;
  projects: { id: string; name: string }[];
  /** Titles for the deliverables listed beside the canvas. */
  threads: { id: string; title: string }[];
  /** A run started elsewhere (the composer) that should open here. */
  openRunId?: string | null;
}) {
  const [list, setList] = useState<Workflow[] | null>(null);
  const [runs, setRuns] = useState<WorkflowRun[] | null>(null);
  const [openRun, setOpenRun] = useState<string | null>(null);
  // The saved workflow whose run form is open, and a saved workflow awaiting a second click to delete.
  const [runFor, setRunFor] = useState<Workflow | null>(null);
  const [runError, setRunError] = useState<string | null>(null);
  const [confirmDelete, setConfirmDelete] = useState<string | null>(null);

  useEffect(() => {
    if (openRunId) setOpenRun(openRunId);
  }, [openRunId]);
  const [openId, setOpenId] = useState<string | null>(null);
  const [draft, setDraft] = useState<Workflow | null>(null);
  const [selected, setSelected] = useState<string | null>(null);
  const [selectedEdge, setSelectedEdge] = useState<number | null>(null);
  const [saveError, setSaveError] = useState<string | null>(null);
  const [hint, setHint] = useState<string | null>(null);
  const [saved, setSaved] = useState<"idle" | "pending" | "saved">("idle");
  const [harness, setHarness] = useState<HarnessList>({ all: [], models: null });
  const latest = useRef<Workflow | null>(null);
  const timer = useRef<number>();
  const saving = useRef(false);
  const again = useRef(false);

  const load = useCallback(async () => {
    if (!rpc) return;
    try {
      setList(await rpc.call<Workflow[]>("workflow.list"));
    } catch (e) {
      setSaveError(e instanceof Error ? e.message : String(e));
    }
  }, [rpc]);

  const loadRuns = useCallback(async () => {
    if (!rpc) return;
    try {
      setRuns(await rpc.call<WorkflowRun[]>("workflow.runs"));
    } catch {
      setRuns([]);
    }
  }, [rpc]);

  useEffect(() => {
    void load();
    void loadRuns();
    if (!rpc) return;
    // Any run change may add, finish or pause a run: re-read the run list.
    return rpc.onNotification(({ method }) => {
      if (method === "workflow.changed") void loadRuns();
    });
  }, [rpc, load, loadRuns]);

  useEffect(() => {
    if (!rpc) return;
    rpc
      .call<{ all: string[]; models: Record<string, string[]> | null }>("harness.list")
      .then((h) => setHarness({ all: h.all ?? [], models: h.models }))
      .catch(() => undefined);
  }, [rpc, load]);

  const open = (w: Workflow) => {
    setOpenRun(null);
    setRunFor(null);
    window.clearTimeout(timer.current);
    setOpenId(w.id ?? null);
    setDraft(w);
    latest.current = w;
    setSelected(null);
    setSaveError(null);
    setSaved("idle");
  };

  // Saves run one at a time: a save asked for while one is in flight runs after
  // it, so the first save of a new workflow never races a second one into a copy.
  const persist = useCallback(
    async (w: Workflow): Promise<void> => {
      if (!rpc) return;
      if (saving.current) {
        again.current = true;
        return;
      }
      saving.current = true;
      setSaved("pending");
      try {
        const out = await rpc.call<Workflow>("workflow.save", w);
        setSaveError(null);
        // Keep the id the first save assigned; any newer edit stays as it is.
        if (latest.current && !latest.current.id) {
          latest.current = { ...latest.current, id: out.id };
          setOpenId(out.id ?? null);
          setDraft(latest.current);
        }
        setSaved(again.current ? "pending" : "saved");
        void load();
      } catch (e) {
        setSaved("idle");
        setSaveError(e instanceof Error ? e.message : String(e));
      } finally {
        saving.current = false;
      }
      if (again.current && latest.current) {
        again.current = false;
        void persist(latest.current);
      }
    },
    [rpc, load],
  );

  const change = (next: Workflow) => {
    latest.current = next;
    setDraft(next);
    setHint(null);
    window.clearTimeout(timer.current);
    setSaved("pending");
    timer.current = window.setTimeout(() => {
      const w = latest.current;
      if (w) void persist(w);
    }, SAVE_DEBOUNCE_MS);
  };

  const remove = async () => {
    if (!rpc || !openId) return;
    window.clearTimeout(timer.current);
    try {
      await rpc.call("workflow.delete", { id: openId });
      setDraft(null);
      setOpenId(null);
      latest.current = null;
      void load();
    } catch (e) {
      setSaveError(e instanceof Error ? e.message : String(e));
    }
  };

  const startRun = async (w: Workflow, f: { project: string; task: string; inputs: Record<string, string> }) => {
    if (!rpc || !w.id) return;
    setRunError(null);
    try {
      const run = await rpc.call<WorkflowRun>("workflow.run", {
        workflowId: w.id,
        projectId: f.project === GENERAL ? "" : f.project,
        general: f.project === GENERAL,
        task: f.task,
        inputs: f.inputs,
      });
      setRunFor(null);
      setOpenRun(run.id);
      void loadRuns();
    } catch (e) {
      setRunError(e instanceof Error ? e.message : String(e));
    }
  };

  const copy = async (w: Workflow) => {
    if (!rpc || !w.id) return;
    try {
      const dup = await rpc.call<Workflow>("workflow.duplicate", { id: w.id });
      await load();
      open(dup);
    } catch (e) {
      setSaveError(e instanceof Error ? e.message : String(e));
    }
  };

  const removeSaved = async (w: Workflow) => {
    if (!rpc || !w.id) return;
    if (confirmDelete !== w.id) {
      setConfirmDelete(w.id);
      return;
    }
    try {
      await rpc.call("workflow.delete", { id: w.id });
      setConfirmDelete(null);
      if (openId === w.id) {
        window.clearTimeout(timer.current);
        setDraft(null);
        setOpenId(null);
        latest.current = null;
      }
      void load();
    } catch (e) {
      setSaveError(e instanceof Error ? e.message : String(e));
    }
  };

  const node = useMemo(() => draft?.nodes.find((n) => n.id === selected) ?? null, [draft, selected]);
  // Picking a node clears the arrow selection and the other way round, so one inspector shows at a time.
  const pickNode = useCallback((id: string | null) => {
    setSelected(id);
    setSelectedEdge(null);
  }, []);
  const pickEdge = useCallback((index: number | null) => {
    setSelectedEdge(index);
    setSelected(null);
  }, []);

  return (
    <div className="wf-page">
      <aside className="wf-list" aria-label="Saved workflows">
        <button
          className="wf-new"
          onClick={() => {
            const w = blankWorkflow();
            open(w);
            void persist(w);
          }}
        >
          New workflow
        </button>
        {runs !== null && runs.length > 0 && (
          <>
            <p className="hint">Runs</p>
            <ul>
              {runs.slice(0, 25).map((r) => (
                <li key={r.id}>
                  <button className={`wf-item${r.id === openRun ? " on" : ""}`} onClick={() => setOpenRun(r.id)}>
                    {r.def.name} <span className="hint">{r.status}</span>
                  </button>
                </li>
              ))}
            </ul>
          </>
        )}
        {list === null && <p className="hint">Loading…</p>}
        {list !== null && list.length === 0 && <p className="hint">No workflows yet.</p>}
        <ul>
          {(list ?? []).map((w) => (
            <li key={w.id} className="wf-row">
              <button className={`wf-item${w.id === openId ? " on" : ""}`} onClick={() => open(w)}>
                {w.name}
              </button>
              <span className="wf-row-actions">
                <button
                  disabled={!rpc || !w.id}
                  onClick={() => {
                    setOpenRun(null);
                    setRunError(null);
                    setRunFor(w);
                  }}
                >
                  Run
                </button>
                <button disabled={!rpc || !w.id} onClick={() => void copy(w)}>
                  Copy
                </button>
                <button className="wf-del" disabled={!rpc || !w.id} onClick={() => void removeSaved(w)}>
                  {confirmDelete === w.id ? "Confirm" : "Delete"}
                </button>
              </span>
            </li>
          ))}
        </ul>
      </aside>

      <section className="wf-editor">
        {runFor !== null ? (
          <RunForm
            workflow={runFor}
            projects={projects}
            error={runError}
            onStart={(f) => void startRun(runFor, f)}
            onCancel={() => setRunFor(null)}
          />
        ) : openRun !== null ? (
          <WorkflowRunView rpc={rpc} runId={openRun} onOpenThread={onOpenThread} />
        ) : draft === null ? (
          <p className="hint">Pick a workflow, or start a new one. Arrows join the steps; a review can send work back.</p>
        ) : (
          <>
            <header className="wf-head">
              <input
                className="wf-name"
                aria-label="Workflow name"
                value={draft.name}
                onChange={(e) => change({ ...draft, name: e.target.value })}
              />
              <span className="wf-saved" aria-live="polite">
                {saved === "pending" ? "Saving…" : saved === "saved" ? "Saved" : ""}
              </span>
              {openId && (
                <button className="wf-del" onClick={remove}>
                  Delete
                </button>
              )}
            </header>
            <div className="wf-body">
              <WorkflowSources rpc={rpc} threads={threads} />
              <WorkflowCanvas
                workflow={draft}
                selectedId={selected}
                onSelect={pickNode}
                selectedEdge={selectedEdge}
                onSelectEdge={pickEdge}
                onChange={change}
                onError={setHint}
                error={hint ?? saveError}
              />
              {draft && selectedEdge !== null && draft.edges[selectedEdge] && (
                <EdgeInspector
                  workflow={draft}
                  index={selectedEdge}
                  error={saveError}
                  onChange={change}
                  onDelete={() => {
                    change({ ...draft, edges: draft.edges.filter((_, i) => i !== selectedEdge) });
                    setSelectedEdge(null);
                  }}
                />
              )}
              {node && (
                <WorkflowInspector
                  workflow={draft}
                  node={node}
                  harnesses={harness.all}
                  models={harness.models ?? {}}
                  onChange={change}
                  onDelete={() => {
                    change({
                      ...draft,
                      nodes: draft.nodes.filter((n) => n.id !== node.id),
                      edges: draft.edges.filter((e) => e.from !== node.id && e.to !== node.id),
                    });
                    setSelected(null);
                  }}
                />
              )}
            </div>
          </>
        )}
      </section>
    </div>
  );
}

/** The project value that starts a run with no project. */
const GENERAL = "general";

/** RunForm asks for the project, the task, and each declared input of a saved
 * workflow, then starts a run. Blank inputs take their defaults. */
function RunForm({
  workflow,
  projects,
  error,
  onStart,
  onCancel,
}: {
  workflow: Workflow;
  projects: { id: string; name: string }[];
  error: string | null;
  onStart: (f: { project: string; task: string; inputs: Record<string, string> }) => void;
  onCancel: () => void;
}) {
  const [project, setProject] = useState(projects[0]?.id ?? GENERAL);
  const [task, setTask] = useState("");
  const [inputs, setInputs] = useState<Record<string, string>>({});
  return (
    <form
      className="wf-runform"
      onSubmit={(e) => {
        e.preventDefault();
        if (task.trim()) onStart({ project, task: task.trim(), inputs });
      }}
    >
      <h3>Run {workflow.name}</h3>
      <label className="wf-field">
        <span>Project</span>
        <select value={project} onChange={(e) => setProject(e.target.value)}>
          {projects.map((p) => (
            <option key={p.id} value={p.id}>
              {p.name}
            </option>
          ))}
          <option value={GENERAL}>General (no project)</option>
        </select>
      </label>
      <label className="wf-field">
        <span>Task</span>
        <textarea rows={3} value={task} onChange={(e) => setTask(e.target.value)} autoFocus />
      </label>
      {(workflow.inputs ?? []).map((input) => (
        <label className="wf-field" key={input.name}>
          <span>{input.label || input.name}</span>
          <input
            value={inputs[input.name] ?? ""}
            placeholder={input.default ?? ""}
            onChange={(e) => setInputs({ ...inputs, [input.name]: e.target.value })}
          />
        </label>
      ))}
      {error && <p className="wf-error" role="alert">{error}</p>}
      <div className="wf-actions">
        <button type="submit" disabled={!task.trim()}>
          Start run
        </button>
        <button type="button" onClick={onCancel}>
          Cancel
        </button>
      </div>
    </form>
  );
}

/** useWorkflowChoices lists the saved workflows for the composer's picker. It is
 * empty while the experiment is off, and reads again when refreshKey changes. */
export function useWorkflowChoices(rpc: Rpc | null, enabled: boolean, refreshKey: unknown): DropdownOption[] {
  const [choices, setChoices] = useState<DropdownOption[]>([]);
  useEffect(() => {
    if (!rpc || !enabled) {
      setChoices([]);
      return;
    }
    let live = true;
    rpc
      .call<Workflow[]>("workflow.list")
      .then((ws) => {
        if (live) setChoices(ws.filter((w) => !!w.id).map((w) => ({ value: w.id as string, label: w.name })));
      })
      .catch(() => {
        if (live) setChoices([]);
      });
    return () => {
      live = false;
    };
  }, [rpc, enabled, refreshKey]);
  return choices;
}
