import { useState } from "react";
import type {
  AutopilotModelView,
  HarnessInfo,
  LeadRuntimeView,
  RoleConfigView,
  SettingsView,
  ThreadState,
  ThreadSummary,
} from "../lib/appTypes";
import { LEADS_HINT, planHint } from "../lib/launch";
import { switchProps } from "../lib/switchProps";
import { ApprovedModelsPicker } from "./ApprovedModelsPicker";
import { AutopilotModelsPicker } from "./AutopilotModelsPicker";
import { Dropdown, type DropdownOption } from "./Dropdown";
import { ThinkingPicker } from "./ThinkingPicker";

export type ThreadSetupProps = {
  settings: SettingsView | null;
  thread: ThreadState | null;
  toggle: (field: "autoMode" | "peerMailbox", value: boolean) => Promise<void>;
  addLead: (count: number) => Promise<void>;
  addingLead: boolean;
  setLeadRuntime: (index: number, rt: LeadRuntimeView) => Promise<void>;
  setSolo: (rt: LeadRuntimeView | null) => Promise<void>;
  /** Turns plan mode on with this panel of planners, or off with null. */
  setPlan: (rts: LeadRuntimeView[] | null) => Promise<void>;
  /** Turns design mode on with this runtime, or off with null. */
  setDesign: (rt: LeadRuntimeView | null) => Promise<void>;
  /** Replaces this thread's auto-mode allowlist; empty inherits the environment's. */
  setAutoApprovedModels: (models: Record<string, string[]>) => Promise<void>;
  /** Replaces the models Autopilot may pick on this thread; the environment's
   * setup in Settings stays as it is. Empty inherits Settings' list. */
  setThreadAutopilotModels: (models: AutopilotModelView[]) => Promise<void>;
  /** Discovered models per harness, for the per-thread auto-mode picker. */
  harnessInfo: HarnessInfo;
  updateRole: (id: string, patch: Partial<RoleConfigView>) => void;
  persistRole: (row: RoleConfigView) => Promise<void>;
  refreshModels: (harness: string) => Promise<void>;
  addModel: (harness: string, model: string) => Promise<void>;
  modelOptions: (harness: string, current: string) => DropdownOption[];
  harnessOptionsFor: (current: string) => DropdownOption[];
  toggleRoleEnabled: (row: RoleConfigView, enabled: boolean) => Promise<void>;
  /** Seconds between workflow status reports while a turn runs; 0 is off. */
  setStatusPeriod: (seconds: number) => Promise<void>;
  /** The active thread's list row: carries its schedule, if one is set. */
  summary: ThreadSummary | null;
  /** The environment's other top-level threads this thread may wait on. */
  scheduleCandidates: ThreadSummary[];
  /** Resolves a thread id to its title, falling back to the raw id. */
  threadTitle: (id: string) => string;
  /** Schedules the current thread to start once every listed thread finishes. */
  schedule: (dependsOn: string[], prompt: string) => Promise<void>;
  /** Cancels the current thread's schedule. */
  unschedule: () => Promise<void>;
};

const STATUS_PERIOD_OPTIONS: DropdownOption[] = [
  { value: "0", label: "Off" },
  { value: "15", label: "Every 15 seconds" },
  { value: "30", label: "Every 30 seconds" },
  { value: "60", label: "Every minute" },
  { value: "120", label: "Every 2 minutes" },
  { value: "300", label: "Every 5 minutes" },
  { value: "600", label: "Every 10 minutes" },
];

/** How a thread runs. Solo, plan and design each run without an orchestrator
 * team, and the decider keeps them exclusive, so one value covers the thread. */
export type RunMode = "team" | "solo" | "plan" | "design";

export function runMode(thread: ThreadState | null): RunMode {
  if (thread?.soloRuntime) return "solo";
  if (thread?.planRuntimes?.length) return "plan";
  if (thread?.designRuntime) return "design";
  return "team";
}

function leadCount(thread: ThreadState | null): number {
  return thread?.leads && thread.leads > 0 ? thread.leads : 1;
}

function runtimeLabel(rt: LeadRuntimeView | null | undefined): string {
  return [rt?.harness, rt?.model].filter(Boolean).join(" · ");
}

/** One line naming how a thread runs, for the setup footer and the empty chat. */
export function setupSummary(thread: ThreadState | null): string {
  if (!thread) return "";
  if (thread.interview) return `PR review · ${runtimeLabel(thread.soloRuntime)}`;
  switch (runMode(thread)) {
    case "solo":
      return `Solo · ${runtimeLabel(thread.soloRuntime)}`;
    case "plan": {
      const n = thread.planRuntimes?.length ?? 0;
      return `Plan · ${n} ${n === 1 ? "planner" : "planners"}`;
    }
    case "design":
      return `Design · ${runtimeLabel(thread.designRuntime)}`;
    default:
      return thread.autoMode ? "Multi-model · auto" : "Multi-model";
  }
}

export type ModeCard = { id: string; title: string; sub: string; disabled?: boolean };

/** A row of large, mutually exclusive choices. Picking the selected card does nothing. */
export function ModeCards({
  label,
  cards,
  value,
  onPick,
}: {
  label: string;
  cards: ModeCard[];
  value: string;
  onPick: (id: string) => void;
}) {
  return (
    <div className="setup-mode-cards" role="group" aria-label={label}>
      {cards.map((c) => (
        <button
          key={c.id}
          type="button"
          className={`setup-mode-card${c.id === value ? " on" : ""}`}
          aria-pressed={c.id === value}
          disabled={c.disabled}
          onClick={() => c.id !== value && onPick(c.id)}
        >
          <span className="setup-mode-title">{c.title}</span>
          <span className="setup-mode-sub">{c.sub}</span>
        </button>
      ))}
    </div>
  );
}

/** Auto mode: the orchestrator picks each task's runtime. Its row spans the setup width. */
function AutoModeToggle({ thread, toggle }: Pick<ThreadSetupProps, "thread" | "toggle">) {
  const on = !!thread?.autoMode;
  return (
    <div
      className={`toggle setup-auto${on ? " on" : ""}`}
      {...switchProps(on, () => thread && toggle("autoMode", !on))}
    >
      <span className="sw" />
      <span className="setup-auto-text">
        <span className="setup-auto-title">Auto mode</span>
        <span className="setup-auto-sub">The orchestrator picks each task's model and harness.</span>
      </span>
    </div>
  );
}

/** The thread's own auto-mode allowlist. Empty falls back to the environment's
 * approved models; a non-empty list is what the orchestrator may pick from. */
function AutoModelsPicker({
  thread,
  setAutoApprovedModels,
  harnessInfo,
}: Pick<ThreadSetupProps, "thread" | "setAutoApprovedModels" | "harnessInfo">) {
  if (!thread?.autoMode) return null;
  return (
    <div className="field" style={{ marginTop: 10 }}>
      <span>Auto mode models for this thread</span>
      <ApprovedModelsPicker
        value={thread.autoApprovedModels ?? {}}
        onChange={(next) => setAutoApprovedModels(next).catch(() => undefined)}
        models={harnessInfo.models}
        harnessOrder={harnessInfo.all}
      />
      <p className="hint">Empty inherits the environment's approved models.</p>
    </div>
  );
}

/** The models Autopilot may pick for this thread. It starts from Settings'
 * list; changes stay on this thread and never touch the environment's
 * defaults. Autopilot's own note in the thread still carries its picks. */
export function ThreadAutopilotModels({
  settings,
  thread,
  setThreadAutopilotModels,
  harnessInfo,
}: Pick<ThreadSetupProps, "settings" | "thread" | "setThreadAutopilotModels" | "harnessInfo">) {
  const autopilot = settings?.autopilot;
  if (!autopilot || autopilot.mode === "off" || !thread) return null;
  return (
    <div className="field" style={{ marginTop: 12 }}>
      <span>Autopilot models for this thread</span>
      <AutopilotModelsPicker
        value={thread.autopilotModels ?? autopilot.models}
        onChange={(next) => setThreadAutopilotModels(next).catch(() => undefined)}
        models={harnessInfo.models}
        harnessOrder={harnessInfo.all}
      />
      <p className="hint">
        {thread.autopilotModels
          ? "This thread picks from its own list; the environment's setup is untouched."
          : "Same models as Settings' Autopilot. Changing them here applies to this thread only."}
      </p>
      {thread.autopilotModels && (
        <button
          type="button"
          className="sm"
          onClick={() => setThreadAutopilotModels([]).catch(() => undefined)}
        >
          Use Settings' models
        </button>
      )}
    </div>
  );
}

/** The pickers every runtime row needs: harness, model and thinking, plus the
 * callbacks that discover and add models. */
export type RuntimePickerProps = Pick<
  ThreadSetupProps,
  "refreshModels" | "addModel" | "modelOptions" | "harnessOptionsFor"
> & {
  disabled?: boolean;
};

/** One runtime's harness, model and thinking pickers. Every mode's row is this
 * triple, so solo, plan and design all share it. */
export function RuntimeRow({
  label,
  runtime,
  setRuntime,
  disabled,
  refreshModels,
  addModel,
  modelOptions,
  harnessOptionsFor,
  harnessLabel,
  inheritedHarness,
  onRemove,
}: RuntimePickerProps & {
  /** The row's name, such as "Solo" or "Designer". */
  label: string;
  runtime?: LeadRuntimeView;
  setRuntime: (rt: LeadRuntimeView) => void;
  /** Replaces the default harness options, such as the lead's inherit row. */
  harnessLabel?: (current: string) => DropdownOption[];
  /** The harness an empty row inherits, used to discover its models; the
   * lead rows inherit the Orchestrator role. */
  inheritedHarness?: string;
  /** Adds a remove button after the pickers; a plan row uses it. */
  onRemove?: () => void;
}) {
  const harness = runtime?.harness ?? "";
  const effective = harness || inheritedHarness || "";
  const model = runtime?.model ?? "";
  const variant = runtime?.variant ?? "";
  const patch = (next: Partial<LeadRuntimeView>) =>
    setRuntime({ harness, model, variant, ...next });
  return (
    <div className={`role-edit${onRemove ? " has-remove" : ""}`}>
      <span className="rn">{label}</span>
      <Dropdown
        value={harness}
        options={harnessLabel ? harnessLabel(harness) : harnessOptionsFor(harness)}
        disabled={disabled}
        // A model and a thinking level both belong to one harness.
        onChange={(v) => setRuntime({ harness: v, model: "", variant: "" })}
      />
      <Dropdown
        value={model}
        options={modelOptions(effective, model)}
        searchable
        placeholder="model (default)"
        disabled={disabled}
        onRefresh={() => refreshModels(effective).catch(() => undefined)}
        addLabel="Add model"
        onAdd={(m) => {
          addModel(effective, m)
            .then(() => patch({ model: m }))
            .catch(() => undefined);
        }}
        onChange={(v) => patch({ model: v })}
      />
      <ThinkingPicker
        harness={effective}
        value={variant}
        disabled={disabled}
        onChange={(v) => patch({ variant: v })}
      />
      {onRemove && (
        <button type="button" className="row-remove" aria-label={`Remove ${label}`} title="Remove" onClick={onRemove}>
          −
        </button>
      )}
    </div>
  );
}

/** The setup view's version of RuntimeRow: its per-thread setters are async
 * RPCs, so they are fired without blocking the picker. */
export type RuntimePickersProps = RuntimePickerProps & {
  /** The row's name, such as "Solo" or "Designer". */
  label: string;
  runtime?: LeadRuntimeView;
  setRuntime: (rt: LeadRuntimeView) => Promise<void>;
};

export function RuntimePickers({ setRuntime, ...rest }: RuntimePickersProps) {
  return <RuntimeRow {...rest} setRuntime={(rt) => void setRuntime(rt)} />;
}

/** The most planners a panel holds; mirrors contracts.MaxPlanners. */
export const MAX_PLANNERS = 4;

/** The first harness a mode can pin: the thread's current one, else the
 * Orchestrator role's, else the first enabled one. Shared with the wizard so a
 * mode switch keeps the harness the user already picked. */
export function firstHarness(
  current: string,
  settings: SettingsView | null,
  harnessOptionsFor: ThreadSetupProps["harnessOptionsFor"],
): string {
  const orchHarness = settings?.roles.find((r) => r.id === "orchestrator")?.harness ?? "";
  return current || orchHarness || harnessOptionsFor("")[0]?.value || "";
}

/** The harness a thread's solo, plan or design runtime already pinned, if any. */
export function threadModeHarness(thread: ThreadState | null): string {
  return (
    thread?.soloRuntime?.harness ||
    thread?.designRuntime?.harness ||
    thread?.planRuntimes?.[0]?.harness ||
    ""
  );
}

/** The plan panel: one row per planner. A single planner is a solo plan; more
 * draft independently and the first one merges their drafts. */
export type PlanPickersProps = Pick<
  ThreadSetupProps,
  "thread" | "setPlan" | "refreshModels" | "addModel" | "modelOptions" | "harnessOptionsFor"
>;

export function PlanPickers({
  thread,
  setPlan,
  refreshModels,
  addModel,
  modelOptions,
  harnessOptionsFor,
}: PlanPickersProps) {
  const panel = thread?.planRuntimes ?? [];
  const patch = (i: number, next: LeadRuntimeView) =>
    setPlan(panel.map((rt, j) => (j === i ? next : rt)));
  return (
    <div className="plan-panel">
      {panel.map((rt, i) => {
        const harness = rt.harness ?? "";
        const model = rt.model ?? "";
        const variant = rt.variant ?? "";
        return (
          <div className={`role-edit${panel.length > 1 ? " has-switch" : ""}`} key={i}>
            <span className="rn">{panel.length > 1 && i === 0 ? "Planner 1 · merges" : `Planner ${i + 1}`}</span>
            <Dropdown
              value={harness}
              options={harnessOptionsFor(harness)}
              disabled={!thread}
              onChange={(v) => patch(i, { harness: v })}
            />
            <Dropdown
              value={model}
              options={modelOptions(harness, model)}
              searchable
              placeholder="model (default)"
              disabled={!thread}
              onRefresh={() => refreshModels(harness).catch(() => undefined)}
              addLabel="Add model"
              onAdd={(m) => {
                addModel(harness, m)
                  .then(() => patch(i, { harness, model: m, variant }))
                  .catch(() => undefined);
              }}
              onChange={(v) => patch(i, { harness, model: v, variant })}
            />
            <ThinkingPicker
              harness={harness}
              value={variant}
              disabled={!thread}
              onChange={(v) => patch(i, { harness, model, variant: v })}
            />
            {panel.length > 1 && (
              <button
                type="button"
                className="lead-add"
                aria-label={`Remove planner ${i + 1}`}
                title="Remove planner"
                onClick={() => setPlan(panel.filter((_, j) => j !== i))}
              >
                −
              </button>
            )}
          </div>
        );
      })}
      <button
        type="button"
        className="lead-add"
        aria-label="Add a planner"
        title="Add a planner"
        disabled={!thread || panel.length === 0 || panel.length >= MAX_PLANNERS}
        onClick={() => setPlan([...panel, { harness: panel[panel.length - 1]?.harness ?? "" }])}
      >
        +
      </button>
      <p className="hint">{planHint(panel.length)}</p>
    </div>
  );
}

/** The one-line explanation of what auto mode changes about the roles below. */
function ModeHint({ thread }: Pick<ThreadSetupProps, "thread">) {
  return (
    <p className="hint">
      {thread?.autoMode
        ? "Auto mode is on — the orchestrator picks each task's model and harness. Other roles are parked."
        : "Roles are global: their harness and model apply to every thread on the next turn. Leads below are per thread."}
    </p>
  );
}

/** The global role table: one row per role with harness, model and on/off. */
function RoleTable({
  settings,
  thread,
  updateRole,
  persistRole,
  refreshModels,
  addModel,
  modelOptions,
  harnessOptionsFor,
  toggleRoleEnabled,
}: Pick<
  ThreadSetupProps,
  | "thread"
  | "updateRole"
  | "persistRole"
  | "refreshModels"
  | "addModel"
  | "modelOptions"
  | "harnessOptionsFor"
  | "toggleRoleEnabled"
> & { settings: SettingsView }) {
  return (
    <>
      <div className="role-edit setup-role-head has-switch" aria-hidden="true">
        <span>Role</span>
        <span>Harness</span>
        <span>Model</span>
        <span>Thinking</span>
        <span>On</span>
      </div>
      {settings.roles.map((r) => {
        const parked = !!thread?.autoMode && r.id !== "orchestrator";
        return (
          <div
            className={`role-edit has-switch${parked ? " parked" : ""}${r.enabled ? "" : " off"}`}
            key={r.id}
            title={parked ? "Parked while auto mode is on — the orchestrator decides this role's runtime" : undefined}
          >
            <span className="rn">
              {r.name}
              {r.experimental && <span className="badge experimental">Experimental</span>}
            </span>
            <Dropdown
              value={r.harness}
              options={harnessOptionsFor(r.harness)}
              disabled={parked}
              onChange={(v) => {
                // A thinking level belongs to one harness; a new harness starts at its default.
                const row = { ...r, harness: v, variant: "" };
                updateRole(r.id, { harness: v, variant: "" });
                persistRole(row).catch(() => undefined);
                refreshModels(v).catch(() => undefined);
              }}
            />
            <Dropdown
              value={r.model}
              options={modelOptions(r.harness, r.model)}
              searchable
              align="end"
              placeholder="model (default)"
              disabled={parked}
              onRefresh={() => refreshModels(r.harness).catch(() => undefined)}
              addLabel="Add model"
              onAdd={(m) => {
                addModel(r.harness, m)
                  .then(() => {
                    const row = { ...r, model: m };
                    updateRole(r.id, { model: m });
                    persistRole(row).catch(() => undefined);
                  })
                  .catch(() => undefined);
              }}
              onChange={(v) => {
                const row = { ...r, model: v };
                updateRole(r.id, { model: v });
                persistRole(row).catch(() => undefined);
              }}
            />
            <ThinkingPicker
              harness={r.harness}
              value={r.variant}
              disabled={parked}
              onChange={(v) => {
                const row = { ...r, variant: v };
                updateRole(r.id, { variant: v });
                persistRole(row).catch(() => undefined);
              }}
            />
            <div
              className={`toggle role-switch${r.enabled ? " on" : ""}${r.required ? " disabled" : ""}`}
              {...switchProps(r.enabled, () => toggleRoleEnabled(r, !r.enabled).catch(() => undefined))}
              aria-disabled={r.required}
              aria-label={`${r.enabled ? "Disable" : "Enable"} ${r.name}`}
              title={r.required ? "Required" : r.enabled ? "Disable this role" : "Enable this role"}
            >
              <span className="sw" />
            </div>
          </div>
        );
      })}
    </>
  );
}

/** Per-thread lead count and runtime overrides. */
function LeadsBlock({
  settings,
  thread,
  addLead,
  addingLead,
  setLeadRuntime,
  refreshModels,
  addModel,
  modelOptions,
  harnessOptionsFor,
}: Pick<
  ThreadSetupProps,
  | "thread"
  | "addLead"
  | "addingLead"
  | "setLeadRuntime"
  | "refreshModels"
  | "addModel"
  | "modelOptions"
  | "harnessOptionsFor"
> & { settings: SettingsView }) {
  const count = leadCount(thread);
  return (
    <div className="lead-block">
      <div className="lead-head">
        <span className="rn">Leads</span>
      </div>
      <p className="hint">{LEADS_HINT} Changes apply to the next turn.</p>
      {Array.from({ length: count }, (_, i) => {
        const ov: LeadRuntimeView = thread?.leadRuntimes?.[i] ?? {};
        const harness = ov.harness ?? "";
        const model = ov.model ?? "";
        const variant = ov.variant ?? "";
        const orch = settings.roles.find((r) => r.id === "orchestrator");
        const effective = harness || orch?.harness || "";
        return (
          <div className="role-edit" key={i}>
            <span className="rn">Lead {i + 1}</span>
            <Dropdown
              value={harness}
              options={[
                { value: "", label: `Orchestrator (${orch?.harness ?? "default"})` },
                ...harnessOptionsFor(harness),
              ]}
              disabled={!thread}
              onChange={(v) => setLeadRuntime(i, { harness: v })}
            />
            <Dropdown
              value={model}
              options={modelOptions(effective, model)}
              searchable
              placeholder="model (default)"
              disabled={!thread}
              onRefresh={() => refreshModels(effective).catch(() => undefined)}
              addLabel="Add model"
              onAdd={(m) => {
                addModel(effective, m)
                  .then(() => setLeadRuntime(i, { harness, model: m, variant }))
                  .catch(() => undefined);
              }}
              onChange={(v) => setLeadRuntime(i, { harness, model: v, variant })}
            />
            <ThinkingPicker
              harness={effective}
              value={variant}
              disabled={!thread}
              onChange={(v) => setLeadRuntime(i, { harness, model, variant: v })}
            />
          </div>
        );
      })}
      <button
        type="button"
        className="lead-add"
        aria-label="Add a lead"
        title="Add a lead"
        disabled={!thread || addingLead}
        onClick={() => addLead(count + 1)}
      >
        +
      </button>
    </div>
  );
}

/** The peer-messaging toggle and its explanation. */
function PeerMessaging({ thread, toggle }: Pick<ThreadSetupProps, "thread" | "toggle">) {
  const multiLead = leadCount(thread) > 1;
  const peerOn = !!thread?.peerMailbox || multiLead;
  return (
    <div className="setup-peer">
      <div
        className={`toggle${peerOn ? " on" : ""}`}
        {...switchProps(peerOn, () => thread && !multiLead && toggle("peerMailbox", !thread.peerMailbox))}
        aria-disabled={multiLead || !thread}
        title="Let leads message each other"
      >
        <span className="sw" /> Peer messaging
      </div>
      <p className="hint">
        {multiLead
          ? "Required with more than one lead."
          : "Lets leads message each other. Needed when you run more than one lead."}
      </p>
    </div>
  );
}

/** Per-thread run settings: the mode cards, the selected mode's settings
 * inline, then status reports and schedule. Shared by the pre-run setup view
 * and the aside models tab, so both edit the same handlers. */
export function ThreadSetup({
  settings,
  thread,
  toggle,
  addLead,
  addingLead,
  setLeadRuntime,
  setSolo,
  setPlan,
  setDesign,
  setAutoApprovedModels,
  setThreadAutopilotModels,
  harnessInfo,
  updateRole,
  persistRole,
  refreshModels,
  addModel,
  modelOptions,
  harnessOptionsFor,
  toggleRoleEnabled,
  setStatusPeriod,
  summary,
  scheduleCandidates,
  threadTitle,
  schedule,
  unschedule,
}: ThreadSetupProps) {
  const mode = runMode(thread);
  const currentHarness = threadModeHarness(thread);
  const harness = firstHarness(currentHarness, settings, harnessOptionsFor);

  const pick = (id: string) => {
    if (!thread) return;
    if (id === "team") {
      if (mode === "solo") void setSolo(null);
      if (mode === "plan") void setPlan(null);
      if (mode === "design") void setDesign(null);
    } else if (id === "solo") {
      void setSolo({ harness });
    } else if (id === "plan") {
      void setPlan([{ harness }]);
    } else {
      void setDesign({ harness });
    }
  };
  const cards: ModeCard[] = [
    { id: "team", title: "Multi-model", sub: "An orchestrator dispatches a team", disabled: !thread },
    { id: "solo", title: "Solo", sub: "One agent runs the whole turn", disabled: !thread || !harness },
    { id: "plan", title: "Plan", sub: "Drafts a plan, changes nothing", disabled: !thread || !harness },
    { id: "design", title: "Design", sub: "Draws diagrams, changes nothing", disabled: !thread || !harness },
  ];

  return (
    <>
      <ModeCards label="How this thread runs" cards={cards} value={mode} onPick={pick} />
      <p className="hint">Changes apply from the next turn.</p>
      {!settings && <p className="hint">Loading roles…</p>}
      {settings && mode === "solo" && (
        <RuntimePickers
          label="Solo"
          disabled={!thread}
          runtime={thread?.soloRuntime}
          setRuntime={setSolo}
          refreshModels={refreshModels}
          addModel={addModel}
          modelOptions={modelOptions}
          harnessOptionsFor={harnessOptionsFor}
        />
      )}
      {settings && mode === "plan" && (
        <PlanPickers
          thread={thread}
          setPlan={setPlan}
          refreshModels={refreshModels}
          addModel={addModel}
          modelOptions={modelOptions}
          harnessOptionsFor={harnessOptionsFor}
        />
      )}
      {settings && mode === "design" && (
        <RuntimePickers
          label="Designer"
          disabled={!thread}
          runtime={thread?.designRuntime}
          setRuntime={setDesign}
          refreshModels={refreshModels}
          addModel={addModel}
          modelOptions={modelOptions}
          harnessOptionsFor={harnessOptionsFor}
        />
      )}
      {settings && mode === "team" && (
        <TeamSettings
          settings={settings}
          thread={thread}
          toggle={toggle}
          addLead={addLead}
          addingLead={addingLead}
          setLeadRuntime={setLeadRuntime}
          setAutoApprovedModels={setAutoApprovedModels}
          harnessInfo={harnessInfo}
          updateRole={updateRole}
          persistRole={persistRole}
          refreshModels={refreshModels}
          addModel={addModel}
          modelOptions={modelOptions}
          harnessOptionsFor={harnessOptionsFor}
          toggleRoleEnabled={toggleRoleEnabled}
        />
      )}
      <ThreadAutopilotModels
        settings={settings}
        thread={thread}
        setThreadAutopilotModels={setThreadAutopilotModels}
        harnessInfo={harnessInfo}
      />
      {settings && (
        <>
          <StatusReportsSection thread={thread} setStatusPeriod={setStatusPeriod} />
          {/* Subthreads cannot be scheduled: their parent owns when they run. */}
          {summary && !summary.parentThreadId && (
            <ScheduleSection
              summary={summary}
              candidates={scheduleCandidates}
              threadTitle={threadTitle}
              schedule={schedule}
              unschedule={unschedule}
            />
          )}
        </>
      )}
    </>
  );
}

/** The multi-agent settings: the auto-mode row, the global role table, per-thread
 * leads and peer messaging. Shown when a thread runs as a multi-model team. */
export type TeamSettingsProps = Pick<
  ThreadSetupProps,
  | "thread"
  | "toggle"
  | "addLead"
  | "addingLead"
  | "setLeadRuntime"
  | "setAutoApprovedModels"
  | "harnessInfo"
  | "updateRole"
  | "persistRole"
  | "refreshModels"
  | "addModel"
  | "modelOptions"
  | "harnessOptionsFor"
  | "toggleRoleEnabled"
> & {
  settings: SettingsView;
};

export function TeamSettings({
  settings,
  thread,
  toggle,
  addLead,
  addingLead,
  setLeadRuntime,
  setAutoApprovedModels,
  harnessInfo,
  updateRole,
  persistRole,
  refreshModels,
  addModel,
  modelOptions,
  harnessOptionsFor,
  toggleRoleEnabled,
}: TeamSettingsProps) {
  return (
    <>
      <AutoModeToggle thread={thread} toggle={toggle} />
      <AutoModelsPicker
        thread={thread}
        setAutoApprovedModels={setAutoApprovedModels}
        harnessInfo={harnessInfo}
      />
      <ModeHint thread={thread} />
      <RoleTable
        settings={settings}
        thread={thread}
        updateRole={updateRole}
        persistRole={persistRole}
        refreshModels={refreshModels}
        addModel={addModel}
        modelOptions={modelOptions}
        harnessOptionsFor={harnessOptionsFor}
        toggleRoleEnabled={toggleRoleEnabled}
      />
      <LeadsBlock
        settings={settings}
        thread={thread}
        addLead={addLead}
        addingLead={addingLead}
        setLeadRuntime={setLeadRuntime}
        refreshModels={refreshModels}
        addModel={addModel}
        modelOptions={modelOptions}
        harnessOptionsFor={harnessOptionsFor}
      />
      <PeerMessaging thread={thread} toggle={toggle} />
    </>
  );
}

/** How often a running turn posts a workflow status report into the chat. */
export type StatusReportsSectionProps = Pick<ThreadSetupProps, "thread" | "setStatusPeriod">;

export function StatusReportsSection({ thread, setStatusPeriod }: StatusReportsSectionProps) {
  const statusPeriod = thread?.statusPeriodSeconds ?? 0;
  const statusPeriodValue = String(statusPeriod);
  const statusPeriodOptions = STATUS_PERIOD_OPTIONS.some((o) => o.value === statusPeriodValue)
    ? STATUS_PERIOD_OPTIONS
    : [
        ...STATUS_PERIOD_OPTIONS,
        { value: statusPeriodValue, label: `Every ${statusPeriod} seconds` },
      ];
  return (
    <div className="lead-block">
      <div className="lead-head">
        <span className="rn">Status reports</span>
      </div>
      <div className="role-edit">
        <span className="rn">Period</span>
        <Dropdown
          value={statusPeriodValue}
          options={statusPeriodOptions}
          disabled={!thread}
          onChange={(v) => setStatusPeriod(Number(v)).catch(() => undefined)}
        />
      </div>
      <p className="hint">
        Posts a short workflow status (agents, tasks, elapsed) into the chat while a turn runs, even
        when the orchestrator is busy. Takes effect on the next turn; zero turns it off.
      </p>
    </div>
  );
}

/** Rows in the flow diagram: one per waited-on thread, so the wires line up with the pills. */
const FLOW_ROW = 24;
const FLOW_WIRE = 48;

/** A thread the schedule waits on, drawn as a pill feeding the scheduled thread. */
type FlowSource = { id: string; label: string };

/** The schedule as a picture: the waited-on threads wire into this thread. */
function ScheduleFlow({ sources, target }: { sources: FlowSource[]; target: string }) {
  const height = Math.max(sources.length, 1) * FLOW_ROW;
  const mid = height / 2;
  const cx = FLOW_WIRE / 2;
  return (
    <div className="sched-flow" aria-label="Schedule flow">
      <div className="sched-flow-src">
        {sources.length === 0 && <span className="sched-flow-empty">Pick threads to wait on</span>}
        {sources.map((s) => (
          <span key={s.id} className="sched-node" title={s.label}>
            {s.label}
          </span>
        ))}
      </div>
      <svg
        className="sched-flow-wire"
        width={FLOW_WIRE}
        height={height}
        viewBox={`0 0 ${FLOW_WIRE} ${height}`}
        aria-hidden="true"
      >
        {sources.map((s, i) => {
          const y = i * FLOW_ROW + FLOW_ROW / 2;
          return <path key={s.id} d={`M0 ${y} C ${cx} ${y} ${cx} ${mid} ${FLOW_WIRE} ${mid}`} />;
        })}
      </svg>
      <div className="sched-flow-dst">
        <span className="sched-node sched-node-target" title={target}>
          {target}
        </span>
      </div>
    </div>
  );
}

/** The thread's schedule: pick the running threads and subthreads it waits on,
 * see them wire into this thread, and set the prompt to run when they finish —
 * or cancel the schedule while it waits. */
export function ScheduleSection({
  summary,
  candidates,
  threadTitle,
  schedule,
  unschedule,
}: {
  summary: ThreadSummary;
  candidates: ThreadSummary[];
  threadTitle: (id: string) => string;
  schedule: (dependsOn: string[], prompt: string) => Promise<void>;
  unschedule: () => Promise<void>;
}) {
  const [selected, setSelected] = useState<ReadonlySet<string>>(() => new Set());
  const [prompt, setPrompt] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);

  const cancel = () => {
    setBusy(true);
    setError(null);
    unschedule()
      .catch((e) => setError(e instanceof Error ? e.message : String(e)))
      .finally(() => setBusy(false));
  };

  if (summary.waiting) {
    const waiting = summary.waiting;
    return (
      <div className="lead-block">
        <div className="lead-head">
          <span className="rn">Schedule</span>
          <span className="pill wait">◷ Waiting</span>
        </div>
        <ScheduleFlow
          sources={waiting.dependsOn.map((id) => ({ id, label: threadTitle(id) }))}
          target={summary.title}
        />
        <div className="setup-waiting-prompt" title={waiting.prompt}>
          {waiting.prompt}
        </div>
        <button type="button" disabled={busy} onClick={cancel}>
          {busy ? "Cancelling…" : "Cancel schedule"}
        </button>
        {error && <p className="hint err-text">{error}</p>}
      </div>
    );
  }

  // Only candidates that are still running count: one that stopped while it was
  // selected drops out of both the wires and the submitted dependencies.
  const chosen = candidates.filter((c) => selected.has(c.id));

  const toggle = (id: string) =>
    setSelected((prev) => {
      const next = new Set(prev);
      if (next.has(id)) next.delete(id);
      else next.add(id);
      return next;
    });
  const submit = () => {
    setBusy(true);
    setError(null);
    schedule(
      chosen.map((c) => c.id),
      prompt,
    )
      .then(() => {
        setSelected(new Set());
        setPrompt("");
      })
      .catch((e) => setError(e instanceof Error ? e.message : String(e)))
      .finally(() => setBusy(false));
  };

  return (
    <div className="lead-block">
      <div className="lead-head">
        <span className="rn">Schedule</span>
      </div>
      <p className="hint">
        Start this thread once the running threads you pick finish. Only running threads and
        subthreads can be waited on.
      </p>
      {candidates.length === 0 ? (
        <div className="sched-empty">Nothing is running. Start a thread, then schedule behind it.</div>
      ) : (
        <div className="sched-cards" role="group" aria-label="Running threads">
          {candidates.map((c) => {
            const on = selected.has(c.id);
            const running = c.runningAgents ?? 0;
            return (
              <label key={c.id} className={`sched-card${on ? " on" : ""}`} title={c.title}>
                <input type="checkbox" checked={on} onChange={() => toggle(c.id)} />
                <span className="sched-card-body">
                  <span className="sched-card-title">
                    <span className="dot running" aria-hidden="true" />
                    {c.title}
                  </span>
                  <span className="sched-card-meta">
                    {c.parentThreadId ? `Subthread of ${threadTitle(c.parentThreadId)}` : "Thread"} ·{" "}
                    {running} running
                  </span>
                </span>
              </label>
            );
          })}
        </div>
      )}
      <ScheduleFlow
        sources={chosen.map((c) => ({ id: c.id, label: c.title }))}
        target={summary.title}
      />
      <textarea
        className="schedule-prompt-input"
        rows={3}
        placeholder="Prompt to run when the threads finish…"
        value={prompt}
        onChange={(e) => setPrompt(e.target.value)}
      />
      <div className="schedule-actions">
        <button
          type="button"
          className="primary"
          disabled={busy || chosen.length === 0 || prompt.trim() === ""}
          onClick={submit}
        >
          {busy ? "Scheduling…" : "Schedule"}
        </button>
        {error && <span className="err-text">{error}</span>}
      </div>
    </div>
  );
}

