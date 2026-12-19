import { useEffect, useRef } from "react";
import { DesignersStepper, MAX_PLANNERS, RuntimeRow, type RuntimePickerProps } from "./ThreadSetup";
import {
  LAUNCH_MODES,
  LEADS_HINT,
  configProblem,
  planHint,
  withMode,
  type LaunchConfig,
  type LaunchTeam,
} from "../lib/launch";
import type { LeadRuntimeView } from "../lib/appTypes";
import type { OverlayProject } from "../lib/overlay";
import { Dropdown } from "./Dropdown";

export type LaunchPanelProps = RuntimePickerProps & {
  config: LaunchConfig;
  setConfig: (cfg: LaunchConfig) => void;
  /** The enabled harness keys; a config that pins none cannot launch. */
  harnesses: string[];
  /** Every project; the thread lands in the selected one. */
  projects: OverlayProject[];
  project: OverlayProject | null;
  setProject: (project: OverlayProject) => void;
  prompt: string;
  setPrompt: (prompt: string) => void;
  /** The pull or merge request a review reads; empty reviews the branch the
   * project is on. */
  reviewUrl: string;
  setReviewUrl: (url: string) => void;
  /** Starts the thread with this config and first prompt. */
  onLaunch: () => void;
  /** Back to the search list without starting anything. */
  onCancel: () => void;
  busy: boolean;
};

/**
 * The launcher's start view: pick what to start, then who runs it. It is the
 * wizard's Mode and Models steps in one panel, so a thread's model config is
 * changeable before its first turn instead of only after it (the launcher used
 * to create the thread and start a turn with whatever the roles held).
 */
export function LaunchPanel({
  config,
  setConfig,
  harnesses,
  projects,
  project,
  setProject,
  prompt,
  setPrompt,
  reviewUrl,
  setReviewUrl,
  onLaunch,
  onCancel,
  busy,
  ...pickers
}: LaunchPanelProps) {
  const set = (patch: Partial<LaunchConfig>) => setConfig({ ...config, ...patch });
  const projectProblem = project ? null : "Pick a project first.";
  const problem = projectProblem ?? configProblem(config, harnesses);
  // The prompt is where focus lands, but a picker can take it; Escape is the
  // way out of either, so it is handled here and not only on the inputs.
  const rootRef = useRef<HTMLElement>(null);
  useEffect(() => {
    rootRef.current?.focus();
  }, []);
  const setRuntime = (key: "solo" | "design", rt: LeadRuntimeView) => set({ [key]: rt });
  const setPlanRow = (i: number, rt: LeadRuntimeView) =>
    set({ plan: config.plan.map((row, j) => (j === i ? rt : row)) });
  const setLead = (i: number, rt: LeadRuntimeView) =>
    set({ leads: config.leads.map((row, j) => (j === i ? rt : row)) });
  const first = config.solo.harness || config.design.harness || config.plan[0]?.harness || config.leads[0]?.harness || harnesses[0] || "";

  return (
    <section
      className="ql-start"
      ref={rootRef}
      tabIndex={-1}
      onKeyDown={(e) => {
        if (e.key !== "Escape" || e.defaultPrevented) return;
        e.preventDefault();
        onCancel();
      }}
    >
      <header className="ql-head">
        <button className="ql-back" onClick={onCancel} title="Back (Esc)">
          ←
        </button>
        <span className="ql-head-title">
          <span>Start a thread</span>
          <span className="ql-head-sub">Pick what to start, then who runs it</span>
        </span>
      </header>

      <div className="ql-start-body">
        <div className="ql-start-row">
          <span className="ql-start-label">Project</span>
          <Dropdown
            value={project?.id ?? ""}
            options={projects.map((p) => ({ value: p.id, label: p.name }))}
            placeholder="Pick a project"
            onChange={(id) => {
              const p = projects.find((x) => x.id === id);
              if (p) setProject(p);
            }}
          />
        </div>

        <div className="ql-start-modes" role="group" aria-label="Thread type">
          {LAUNCH_MODES.map((m) => (
            <button
              key={m.mode}
              type="button"
              className={`ql-mode${config.mode === m.mode ? " on" : ""}`}
              aria-pressed={config.mode === m.mode}
              onClick={() => setConfig(withMode(config, m.mode, first))}
            >
              <span className="ql-mode-title">{m.label}</span>
              <span className="ql-mode-sub">{m.sub}</span>
            </button>
          ))}
        </div>

        {config.mode === "implement" && (
          <div className="ql-start-row">
            <span className="ql-start-label">Run it</span>
            <div className="view-toggle" role="group" aria-label="Implement with">
              {(["team", "solo"] as LaunchTeam[]).map((team) => (
                <button
                  key={team}
                  type="button"
                  className={config.team === team ? "primary" : undefined}
                  aria-pressed={config.team === team}
                  onClick={() => set({ team })}
                >
                  {team === "team" ? "Team" : "Solo"}
                </button>
              ))}
            </div>
            <p className="hint">
              {config.team === "solo"
                ? "One agent runs the whole turn. No orchestrator team."
                : "An orchestrator plans the work and dispatches a team."}
            </p>
          </div>
        )}

        <div className="ql-start-pickers">
          {config.mode === "plan" && (
            <div className="plan-panel">
              {config.plan.map((rt, i) => (
                <RuntimeRow
                  key={i}
                  label={config.plan.length > 1 && i === 0 ? "Planner 1 · merges" : `Planner ${i + 1}`}
                  runtime={rt}
                  setRuntime={(next) => setPlanRow(i, next)}
                  {...pickers}
                  onRemove={
                    config.plan.length > 1
                      ? () => set({ plan: config.plan.filter((_, j) => j !== i) })
                      : undefined
                  }
                />
              ))}
              <button
                type="button"
                className="lead-add"
                aria-label="Add a planner"
                title="Add a planner"
                disabled={config.plan.length === 0 || config.plan.length >= MAX_PLANNERS}
                onClick={() => set({ plan: [...config.plan, config.plan[config.plan.length - 1] ?? {}] })}
              >
                +
              </button>
              <p className="hint">{planHint(config.plan.length)}</p>
            </div>
          )}

          {config.mode === "design" && (
            <>
              <RuntimeRow
                label="Designer"
                runtime={config.design}
                setRuntime={(next) => setRuntime("design", next)}
                {...pickers}
              />
              <DesignersStepper count={config.designers} onCount={(n) => set({ designers: n })} />
            </>
          )}

          {(config.mode === "review" || (config.mode === "implement" && config.team === "solo")) && (
            <RuntimeRow
              label={config.mode === "review" ? "Reviewer" : "Solo"}
              runtime={config.solo}
              setRuntime={(next) => setRuntime("solo", next)}
              {...pickers}
            />
          )}

          {config.mode === "implement" && config.team === "team" && (
            <div className="lead-block">
              <div className="lead-head">
                <span className="rn">Leads</span>
              </div>
              <p className="hint">{LEADS_HINT}</p>
              {config.leads.map((rt, i) => (
                <RuntimeRow
                  key={i}
                  label={`Lead ${i + 1}`}
                  runtime={rt}
                  setRuntime={(next) => setLead(i, next)}
                  {...pickers}
                  onRemove={config.leads.length > 1 ? () => set({ leads: config.leads.filter((_, j) => j !== i) }) : undefined}
                />
              ))}
              <button
                type="button"
                className="lead-add"
                aria-label="Add a lead"
                title="Add a lead"
                onClick={() => set({ leads: [...config.leads, config.leads[config.leads.length - 1] ?? {}] })}
              >
                +
              </button>
            </div>
          )}
        </div>

        {config.mode === "review" && (
          <label className="ql-start-prompt">
            <span className="ql-start-label">Pull request</span>
            <input
              type="url"
              value={reviewUrl}
              placeholder="https://github.com/owner/repo/pull/123"
              spellCheck={false}
              onChange={(e) => setReviewUrl(e.target.value)}
            />
            <span className="hint">
              The branch is fetched from origin into a worktree of its own. Leave it empty to review the branch this
              project is on.
            </span>
          </label>
        )}

        <label className="ql-start-prompt">
          <span className="ql-start-label">First prompt</span>
          <textarea
            rows={2}
            value={prompt}
            placeholder={
              config.mode === "review"
                ? "Optional. Empty starts with “Take in this PR, then walk me through it.”"
                : "What should it work on? (optional: you can type it in the chat)"
            }
            onChange={(e) => setPrompt(e.target.value)}
            onKeyDown={(e) => {
              if (e.key === "Enter" && !e.shiftKey && !e.nativeEvent.isComposing) {
                e.preventDefault();
                if (!problem) onLaunch();
              }
            }}
          />
        </label>
      </div>

      <footer className="ql-foot ql-start-foot">
        {problem ? (
          <span className="ql-notice">{problem}</span>
        ) : (
          <span className="ql-keys">
            <span>
              <kbd className="ql-kbd">↵</kbd> start
            </span>
            <span>
              <kbd className="ql-kbd">esc</kbd> back
            </span>
          </span>
        )}
        <button className="primary" disabled={busy || !!problem} onClick={onLaunch}>
          {busy ? "Starting…" : "Start"}
        </button>
      </footer>
    </section>
  );
}
