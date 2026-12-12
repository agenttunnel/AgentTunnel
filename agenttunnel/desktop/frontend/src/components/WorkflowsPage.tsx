import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import type { Rpc } from "../lib/rpc";
import { CRON_PRESETS, NODE_H, contextNode, cronSummary, type DraggedSource, type Workflow, type WorkflowRun, type WorkflowSchedule } from "../lib/workflow";
import type { DropdownOption } from "./Dropdown";
import { WorkflowCanvas } from "./WorkflowCanvas";
import { EdgeInspector, WorkflowInspector } from "./WorkflowInspector";
import { WorkflowRunView } from "./WorkflowRunView";
import { WorkflowSources } from "./WorkflowSources";
import { useEscapeClose } from "../lib/escape";
import { useDialogFocus } from "../lib/dialogFocus";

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
 * WorkflowsPage lists the saved workflows, then edits one on a canvas. Edits save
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
  // Saved cron schedules, and the workflow whose schedule form is open.
  const [schedules, setSchedules] = useState<WorkflowSchedule[] | null>(null);
  const [scheduleFor, setScheduleFor] = useState<Workflow | null>(null);
  const [scheduleError, setScheduleError] = useState<string | null>(null);

  useEffect(() => {
    if (openRunId) setOpenRun(openRunId);
  }, [openRunId]);
  const [openId, setOpenId] = useState<string | null>(null);
  const [draft, setDraft] = useState<Workflow | null>(null);
  const [selected, setSelected] = useState<string | null>(null);
  const [selectedEdge, setSelectedEdge] = useState<number | null>(null);
  // The node or arrow editor shows as a modal, opened by a click on the canvas.
  const [editing, setEditing] = useState(false);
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

  const loadSchedules = useCallback(async () => {
    if (!rpc) return;
    try {
      setSchedules(await rpc.call<WorkflowSchedule[]>("workflow.schedules"));
    } catch {
      setSchedules([]);
    }
  }, [rpc]);

  useEffect(() => {
    void load();
    void loadRuns();
    void loadSchedules();
    if (!rpc) return;
    // Any run change may add, finish or pause a run: re-read the run list.
    // A schedule firing starts a run, so its next and last times ride along.
    return rpc.onNotification(({ method }) => {
      if (method === "workflow.changed") {
        void loadRuns();
        void loadSchedules();
      }
    });
  }, [rpc, load, loadRuns, loadSchedules]);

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

  // Back to the list: a save still waiting on the debounce goes out first.
  const closeEditor = () => {
    window.clearTimeout(timer.current);
    if (latest.current && saved === "pending") void persist(latest.current);
    setDraft(null);
    setOpenId(null);
    setSelected(null);
    setSelectedEdge(null);
    setEditing(false);
    latest.current = null;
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

  const startSchedule = async (
    w: Workflow,
    f: { project: string; cron: string; task: string; inputs: Record<string, string> },
  ) => {
    if (!rpc || !w.id) return;
    setScheduleError(null);
    try {
      await rpc.call<WorkflowSchedule>("workflow.schedule", {
        workflowId: w.id,
        cron: f.cron,
        task: f.task,
        inputs: f.inputs,
        projectId: f.project === GENERAL ? "" : f.project,
        general: f.project === GENERAL,
      });
      setScheduleFor(null);
      void loadSchedules();
    } catch (e) {
      setScheduleError(e instanceof Error ? e.message : String(e));
    }
  };

  const cancelSchedule = async (id: string) => {
    if (!rpc) return;
    try {
      await rpc.call("workflow.unschedule", { scheduleId: id });
      void loadSchedules();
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
    if (index !== null) setEditing(true);
  }, []);
  const openNode = useCallback((id: string) => setEditing(!!id), []);
  const closeInspector = () => {
    setEditing(false);
    setSelected(null);
    setSelectedEdge(null);
  };
  // A clicked source card lands below the lowest node, ready to be wired in.
  const addSource = (d: DraggedSource) => {
    if (!draft) return;
    const bottom = Math.max(...draft.nodes.map((n) => n.y), 0);
    const n = contextNode(draft, d, 40, bottom + NODE_H + 40);
    change({ ...draft, nodes: [...draft.nodes, n] });
    setSelected(n.id);
  };

  const back = (
    <button
      className="wf-back"
      onClick={() => {
        if (scheduleFor) setScheduleFor(null);
        else if (runFor) setRunFor(null);
        else if (openRun !== null) setOpenRun(null);
        else closeEditor();
      }}
    >
      ← Workflows
    </button>
  );

  // Two pages: the list of workflows and runs, then one workflow's run form,
  // schedule form, run, or editor with the whole width to itself.
  if (scheduleFor !== null) {
    return (
      <div className="wf-page">
        {back}
        <ScheduleForm
          workflow={scheduleFor}
          projects={projects}
          error={scheduleError}
          onSave={(f) => void startSchedule(scheduleFor, f)}
          onCancel={() => setScheduleFor(null)}
        />
      </div>
    );
  }

  if (runFor !== null) {
    return (
      <div className="wf-page">
        {back}
        <RunForm
          workflow={runFor}
          projects={projects}
          error={runError}
          onStart={(f) => void startRun(runFor, f)}
          onCancel={() => setRunFor(null)}
        />
      </div>
    );
  }

  if (openRun !== null) {
    return (
      <div className="wf-page">
        {back}
        <WorkflowRunView rpc={rpc} runId={openRun} onOpenThread={onOpenThread} />
      </div>
    );
  }

  if (draft !== null) {
    return (
      <div className="wf-page">
        <header className="wf-head">
          {back}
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
          <WorkflowSources rpc={rpc} threads={threads} onAdd={addSource} />
          <WorkflowCanvas
            workflow={draft}
            selectedId={selected}
            onSelect={pickNode}
            onOpen={openNode}
            selectedEdge={selectedEdge}
            onSelectEdge={pickEdge}
            onChange={change}
            onError={setHint}
            error={hint ?? saveError}
          />
        </div>
        {editing && (node || (selectedEdge !== null && draft.edges[selectedEdge])) && (
          <InspectorModal onClose={closeInspector}>
            {selectedEdge !== null && draft.edges[selectedEdge] ? (
              <EdgeInspector
                workflow={draft}
                index={selectedEdge}
                error={saveError}
                onChange={change}
                onDelete={() => {
                  change({ ...draft, edges: draft.edges.filter((_, i) => i !== selectedEdge) });
                  closeInspector();
                }}
              />
            ) : (
              node && (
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
                    closeInspector();
                  }}
                />
              )
            )}
          </InspectorModal>
        )}
      </div>
    );
  }

  return (
    <div className="wf-page">
      <header className="wfl-head">
        <h3>Your workflows</h3>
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
      </header>
      {saveError && (
        <p className="wf-error" role="alert">
          {saveError}
        </p>
      )}
      {list === null && <p className="hint">Loading…</p>}
      {list !== null && list.length === 0 && (
        <p className="hint">No workflows yet. Arrows join the steps; a review can send work back.</p>
      )}
      <ul className="wfl-grid" aria-label="Saved workflows">
        {(list ?? []).map((w) => (
          <li key={w.id} className="wfl-card">
            <button className="wfl-open" onClick={() => open(w)}>
              <strong className="wfl-name">{w.name}</strong>
              <span className="wfl-steps">{w.nodes.map((n) => n.label || n.kind).join(" → ")}</span>
              <span className="hint">
                {w.nodes.length} step{w.nodes.length === 1 ? "" : "s"}
                {w.updatedAt ? ` · ${new Date(w.updatedAt).toLocaleDateString()}` : ""}
              </span>
            </button>
            <span className="wf-row-actions">
              <button
                disabled={!rpc || !w.id}
                onClick={() => {
                  setRunError(null);
                  setRunFor(w);
                }}
              >
                Run
              </button>
              <button
                disabled={!rpc || !w.id}
                title={cronSummary((schedules ?? []).find((s) => s.workflowId === w.id)?.cron ?? "")}
                onClick={() => {
                  setScheduleError(null);
                  setScheduleFor(w);
                }}
              >
                Schedule{(schedules ?? []).some((s) => s.workflowId === w.id) ? " •" : ""}
              </button>
              <button disabled={!rpc || !w.id} onClick={() => open(w)}>
                Edit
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
      {runs !== null && runs.length > 0 && (
        <>
          <h3 className="wfl-sub">Runs</h3>
          <ul className="wfl-runs">
            {runs.slice(0, 25).map((r) => (
              <li key={r.id}>
                <button className="wf-item" onClick={() => setOpenRun(r.id)}>
                  {r.def.name} <span className="hint">{r.status}</span>
                </button>
              </li>
            ))}
          </ul>
        </>
      )}
      {schedules !== null && schedules.length > 0 && (
        <>
          <h3 className="wfl-sub">Scheduled</h3>
          <ul className="wfl-runs wf-schedules" aria-label="Scheduled workflows">
            {schedules.map((s) => {
              const wf = (list ?? []).find((w) => w.id === s.workflowId);
              const next = s.nextAt && Date.parse(s.nextAt) > 0 ? new Date(s.nextAt) : null;
              return (
                <li key={s.id} className="wf-schedule">
                  <span className="wf-schedule-main">
                    <strong className="wf-item">{wf?.name ?? s.workflowId}</strong>
                    <span className="hint">{cronSummary(s.cron)}</span>
                    <span className="hint">
                      {next
                        ? `next ${next.toLocaleString()}`
                        : "broken — its cron no longer parses, and it never fires"}
                      {s.lastError ? ` · last try failed: ${s.lastError}` : ""}
                    </span>
                  </span>
                  <span className="wf-row-actions">
                    {s.lastRunId && (
                      <button onClick={() => setOpenRun(s.lastRunId ?? null)} title="Open the run the schedule last started">
                        Last run
                      </button>
                    )}
                    <button className="wf-del" onClick={() => void cancelSchedule(s.id)}>
                      Cancel
                    </button>
                  </span>
                </li>
              );
            })}
          </ul>
        </>
      )}
    </div>
  );
}

/** InspectorModal shows a node or arrow editor over the canvas. Edits save as they are made. */
function InspectorModal({ onClose, children }: { onClose: () => void; children: React.ReactNode }) {
  useEscapeClose(onClose);
  const boxRef = useDialogFocus<HTMLDivElement>();
  return (
    <div className="overlay" onClick={onClose}>
      <div className="sheet wf-modal" role="dialog" aria-modal="true" aria-label="Edit step" tabIndex={-1} ref={boxRef} onClick={(e) => e.stopPropagation()}>
        <div className="sheet-head">
          <strong>Edit</strong>
          <button onClick={onClose}>Done</button>
        </div>
        <div className="sheet-body">{children}</div>
      </div>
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

/** ScheduleForm asks for the project, a cron cadence, the task template, and
 * each declared input, then saves the schedule. It starts from the presets;
 * any five-field cron expression can be typed instead. The daemon validates
 * the whole schedule and the error shows here. */
function ScheduleForm({
  workflow,
  projects,
  error,
  onSave,
  onCancel,
}: {
  workflow: Workflow;
  projects: { id: string; name: string }[];
  error: string | null;
  onSave: (f: { project: string; cron: string; task: string; inputs: Record<string, string> }) => void;
  onCancel: () => void;
}) {
  const firstPreset = CRON_PRESETS[0].value;
  const [project, setProject] = useState(projects[0]?.id ?? GENERAL);
  const [cron, setCron] = useState(firstPreset);
  const [task, setTask] = useState("");
  const [inputs, setInputs] = useState<Record<string, string>>({});
  return (
    <form
      className="wf-runform"
      onSubmit={(e) => {
        e.preventDefault();
        if (task.trim() && cron.trim()) onSave({ project, cron: cron.trim(), task: task.trim(), inputs });
      }}
    >
      <h3>Schedule {workflow.name}</h3>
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
        <span>Repeats</span>
        <select value={CRON_PRESETS.some((p) => p.value === cron) ? cron : ""} onChange={(e) => setCron(e.target.value)}>
          {CRON_PRESETS.map((p) => (
            <option key={p.value} value={p.value}>
              {p.label}
            </option>
          ))}
          <option value="">Custom…</option>
        </select>
        <input
          className="wf-cron"
          value={cron}
          aria-label="Cron expression"
          placeholder="minute hour day month weekday"
          onChange={(e) => setCron(e.target.value)}
        />
        <span className="hint">{cronSummary(cron)}</span>
      </label>
      <label className="wf-field">
        <span>Task each run starts</span>
        <textarea
          rows={3}
          value={task}
          placeholder="What every run should do; {{input}} refs fill from the fields below"
          onChange={(e) => setTask(e.target.value)}
          autoFocus
        />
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
        <button type="submit" disabled={!task.trim() || !cron.trim()}>
          Save schedule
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
