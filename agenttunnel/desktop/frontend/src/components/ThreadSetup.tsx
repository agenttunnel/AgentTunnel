import { useState, type ReactNode } from "react";
import type {
  HarnessInfo,
  LeadRuntimeView,
  RoleConfigView,
  SettingsView,
  ThreadState,
  ThreadSummary,
} from "../App";
import { switchProps } from "../lib/switchProps";
import { ApprovedModelsPicker } from "./ApprovedModelsPicker";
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
  /** Discovered models per harness, for the per-thread auto-mode picker. */
  harnessInfo: HarnessInfo;
  updateRole: (id: string, patch: Partial<RoleConfigView>) => void;
  persistRole: (row: RoleConfigView, prev?: RoleConfigView) => Promise<void>;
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

/** Solo, plan and design all run without an orchestrator team, so the team
 * controls park while any of them is on. */
function parkedBy(thread: ThreadState | null): "solo" | "plan" | "design" | null {
  if (thread?.soloRuntime) return "solo";
  if (thread?.planRuntimes?.length) return "plan";
  if (thread?.designRuntime) return "design";
  return null;
}

function leadCount(thread: ThreadState | null): number {
  return thread?.leads && thread.leads > 0 ? thread.leads : 1;
}

/** The enabled-role chips above the role table; dimmed while solo or plan mode parks them. */
function ModelSummary({ settings, thread }: { settings: SettingsView; thread: ThreadState | null }) {
  const soloOn = !!parkedBy(thread);
  return (
    <div className="model-summary" style={soloOn ? { opacity: 0.45 } : undefined}>
      {thread?.autoMode && <span className="ms-auto">auto</span>}
      {settings.roles
        .filter((r) => r.enabled)
        .map((r) => (
        <span key={r.id}>
          {r.name} <b>{r.model || "default"}</b> {r.harness}
        </span>
      ))}
    </div>
  );
}

/** Auto mode: the orchestrator picks each task's runtime. Parked while solo or plan. */
function AutoModeToggle({ thread, toggle }: Pick<ThreadSetupProps, "thread" | "toggle">) {
  const mode = parkedBy(thread);
  const soloOn = !!mode;
  return (
    <div
      className={`toggle${thread?.autoMode ? " on" : ""}`}
      {...switchProps(!!thread?.autoMode, () =>
        thread && !soloOn && toggle("autoMode", !thread.autoMode),
      )}
      aria-disabled={soloOn || undefined}
      title={
        soloOn
          ? `Parked while ${mode} mode is on — there is no orchestrator team`
          : "Auto mode: the orchestrator picks each task's model and harness"
      }
    >
      <span className="sw" /> Auto mode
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

/** The solo on/off toggle. Turning solo on pins a harness right away: the
 * thread's current solo harness (re-enabling), else the Orchestrator role's,
 * else the first enabled one. With no harness available the toggle stays a
 * no-op instead of sending a would-clear-it-empty string. */
function SoloModeToggle({
  settings,
  thread,
  setSolo,
  harnessOptionsFor,
}: Pick<ThreadSetupProps, "settings" | "thread" | "setSolo" | "harnessOptionsFor">) {
  const soloOn = !!thread?.soloRuntime;
  const soloHarn = thread?.soloRuntime?.harness ?? "";
  const orchHarness = settings?.roles.find((r) => r.id === "orchestrator")?.harness ?? "";
  const firstSoloHarness = soloHarn || orchHarness || harnessOptionsFor("")[0]?.value || "";
  return (
    <div
      className={`toggle${soloOn ? " on" : ""}`}
      {...switchProps(soloOn, () =>
        thread &&
        (soloOn
          ? setSolo(null)
          : firstSoloHarness && setSolo({ harness: firstSoloHarness })),
      )}
      title="Solo mode: one agent on the chosen harness, no orchestrator team"
    >
      <span className="sw" /> Solo mode
    </div>
  );
}

/** One runtime's harness, model and thinking pickers. Solo mode and design
 * mode each show one, so both share it. */
export type RuntimePickersProps = Pick<
  ThreadSetupProps,
  "thread" | "refreshModels" | "addModel" | "modelOptions" | "harnessOptionsFor"
> & {
  /** The row's name, such as "Solo" or "Designer". */
  label: string;
  runtime?: LeadRuntimeView;
  setRuntime: (rt: LeadRuntimeView) => Promise<void>;
};

export function RuntimePickers({
  label,
  thread,
  runtime,
  setRuntime,
  refreshModels,
  addModel,
  modelOptions,
  harnessOptionsFor,
}: RuntimePickersProps) {
  const harness = runtime?.harness ?? "";
  return (
    <div className="role-edit">
      <span className="rn">{label}</span>
      <Dropdown
        value={harness}
        options={harnessOptionsFor(harness)}
        disabled={!thread}
        onChange={(v) => setRuntime({ harness: v })}
      />
      <Dropdown
        value={runtime?.model ?? ""}
        options={modelOptions(harness, runtime?.model ?? "")}
        searchable
        placeholder="model (default)"
        disabled={!thread}
        onRefresh={() => refreshModels(harness).catch(() => undefined)}
        addLabel="Add model"
        onAdd={(m) => {
          addModel(harness, m)
            .then(() => setRuntime({ harness, model: m, variant: runtime?.variant ?? "" }))
            .catch(() => undefined);
        }}
        onChange={(v) => setRuntime({ harness, model: v, variant: runtime?.variant ?? "" })}
      />
      <ThinkingPicker
        harness={harness}
        value={runtime?.variant ?? ""}
        disabled={!thread}
        onChange={(v) => setRuntime({ harness, model: runtime?.model ?? "", variant: v })}
      />
    </div>
  );
}

/** The most planners a panel holds; mirrors contracts.MaxPlanners. */
export const MAX_PLANNERS = 4;

/** The first harness a mode can pin: the thread's current one, else the
 * Orchestrator role's, else the first enabled one. */
function firstHarness(
  current: string,
  settings: SettingsView | null,
  harnessOptionsFor: ThreadSetupProps["harnessOptionsFor"],
): string {
  const orchHarness = settings?.roles.find((r) => r.id === "orchestrator")?.harness ?? "";
  return current || orchHarness || harnessOptionsFor("")[0]?.value || "";
}

/** The plan on/off toggle. Turning plan on starts a solo plan on one harness;
 * add planners to make it a multi-model plan. */
function PlanModeToggle({
  settings,
  thread,
  setPlan,
  harnessOptionsFor,
}: Pick<ThreadSetupProps, "settings" | "thread" | "setPlan" | "harnessOptionsFor">) {
  const planOn = !!thread?.planRuntimes?.length;
  const harness = firstHarness(thread?.soloRuntime?.harness ?? "", settings, harnessOptionsFor);
  return (
    <div
      className={`toggle${planOn ? " on" : ""}`}
      {...switchProps(planOn, () =>
        thread && (planOn ? setPlan(null) : harness && setPlan([{ harness }])),
      )}
      title="Plan mode: planners read the repo and draft a plan, and change nothing"
    >
      <span className="sw" /> Plan mode
    </div>
  );
}

/** The design on/off toggle. Turning design on pins a harness the same way
 * solo mode does; the designer then draws and changes nothing. */
function DesignModeToggle({
  settings,
  thread,
  setDesign,
  harnessOptionsFor,
}: Pick<ThreadSetupProps, "settings" | "thread" | "setDesign" | "harnessOptionsFor">) {
  const designOn = !!thread?.designRuntime;
  const harness = firstHarness(thread?.designRuntime?.harness ?? "", settings, harnessOptionsFor);
  return (
    <div
      className={`toggle${designOn ? " on" : ""}`}
      {...switchProps(designOn, () =>
        thread && (designOn ? setDesign(null) : harness && setDesign({ harness })),
      )}
      title="Design mode: a designer draws the system as diagrams you can edit on a canvas, and changes nothing"
    >
      <span className="sw" /> Design mode
    </div>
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
          <div className="role-edit" key={i}>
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
      <p className="hint">
        {panel.length > 1
          ? "Each planner drafts on its own, from its own angle; planner 1 merges the drafts and records where they differed."
          : "One planner drafts the plan. Add a planner on another model to get independent drafts merged into one."}
      </p>
    </div>
  );
}

/** The one-line explanation of what the current mode parks or applies. */
function ModeHint({ thread }: Pick<ThreadSetupProps, "thread">) {
  const mode = parkedBy(thread);
  return (
    <p className="hint">
      {mode === "solo"
        ? "Solo mode is on — this thread runs one agent and no orchestrator team. Other settings are parked."
        : mode === "plan"
          ? "Plan mode is on — planners draft a plan and change nothing. Other settings are parked."
          : mode === "design"
            ? "Design mode is on — a designer draws the system as diagrams and changes nothing. Other settings are parked."
            : thread?.autoMode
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
  const mode = parkedBy(thread);
  const soloOn = !!mode;
  return (
    <>
      {settings.roles.map((r) => {
        const parked = soloOn || (!!thread?.autoMode && r.id !== "orchestrator");
        return (
          <div
            className={`role-edit has-switch${parked ? " parked" : ""}${r.enabled ? "" : " off"}`}
            key={r.id}
            title={
              parked
                ? soloOn
                  ? `Parked while ${mode} mode is on — this thread has no orchestrator team`
                  : "Parked while auto mode is on — the orchestrator decides this role's runtime"
                : undefined
            }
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
                persistRole(row, r).catch(() => undefined);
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
                    persistRole(row, r).catch(() => undefined);
                  })
                  .catch(() => undefined);
              }}
              onChange={(v) => {
                const row = { ...r, model: v };
                updateRole(r.id, { model: v });
                persistRole(row, r).catch(() => undefined);
              }}
            />
            <ThinkingPicker
              harness={r.harness}
              value={r.variant}
              disabled={parked}
              onChange={(v) => {
                const row = { ...r, variant: v };
                updateRole(r.id, { variant: v });
                persistRole(row, r).catch(() => undefined);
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
  const mode = parkedBy(thread);
  const soloOn = !!mode;
  const count = leadCount(thread);
  return (
    <div
      className="lead-block"
      style={soloOn ? { opacity: 0.45 } : undefined}
      title={soloOn ? `Parked while ${mode} mode is on — no team` : undefined}
    >
      <div className="lead-head">
        <span className="rn">Leads</span>
      </div>
      <p className="hint">
        Each lead runs the Orchestrator's runtime unless you override it here. Changes apply to the next turn.
      </p>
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
              disabled={!thread || soloOn}
              onChange={(v) => setLeadRuntime(i, { harness: v })}
            />
            <Dropdown
              value={model}
              options={modelOptions(effective, model)}
              searchable
              placeholder="model (default)"
              disabled={!thread || soloOn}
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
              disabled={!thread || soloOn}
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
        disabled={!thread || addingLead || soloOn}
        onClick={() => addLead(count + 1)}
      >
        +
      </button>
    </div>
  );
}

/** The peer-messaging toggle and its parking explanation. */
function PeerMessaging({ thread, toggle }: Pick<ThreadSetupProps, "thread" | "toggle">) {
  const mode = parkedBy(thread);
  const soloOn = !!mode;
  const multiLead = leadCount(thread) > 1;
  const peerOn = !!thread?.peerMailbox || multiLead;
  return (
    <div className="setup-peer">
      <div
        className={`toggle${peerOn ? " on" : ""}`}
        {...switchProps(peerOn, () =>
          thread && !multiLead && !soloOn && toggle("peerMailbox", !thread.peerMailbox),
        )}
        aria-disabled={soloOn || multiLead || !thread}
        title="Let leads message each other"
      >
        <span className="sw" /> Peer messaging
      </div>
      <p className="hint">
        {soloOn
          ? `Parked while ${mode} mode is on — there is no team to message.`
          : multiLead
            ? "Required with more than one lead."
            : "Lets leads message each other. Needed when you run more than one lead."}
      </p>
    </div>
  );
}

/** Per-thread run settings plus the global role table. Shared by the pre-run
 * setup view and the aside models tab, so both edit the same handlers. */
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
  const soloOn = !!thread?.soloRuntime;
  const planOn = !!thread?.planRuntimes?.length;
  const designOn = !!thread?.designRuntime;

  return (
    <>
      {settings && <ModelSummary settings={settings} thread={thread} />}
      {!settings && <p className="hint">Loading roles…</p>}
      {settings && (
        <>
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
          >
            <SoloModeToggle
              settings={settings}
              thread={thread}
              setSolo={setSolo}
              harnessOptionsFor={harnessOptionsFor}
            />
            {soloOn && (
              <RuntimePickers
                label="Solo"
                thread={thread}
                runtime={thread?.soloRuntime}
                setRuntime={setSolo}
                refreshModels={refreshModels}
                addModel={addModel}
                modelOptions={modelOptions}
                harnessOptionsFor={harnessOptionsFor}
              />
            )}
            <PlanModeToggle
              settings={settings}
              thread={thread}
              setPlan={setPlan}
              harnessOptionsFor={harnessOptionsFor}
            />
            {planOn && (
              <PlanPickers
                thread={thread}
                setPlan={setPlan}
                refreshModels={refreshModels}
                addModel={addModel}
                modelOptions={modelOptions}
                harnessOptionsFor={harnessOptionsFor}
              />
            )}
            <DesignModeToggle
              settings={settings}
              thread={thread}
              setDesign={setDesign}
              harnessOptionsFor={harnessOptionsFor}
            />
            {designOn && (
              <RuntimePickers
                label="Designer"
                thread={thread}
                runtime={thread?.designRuntime}
                setRuntime={setDesign}
                refreshModels={refreshModels}
                addModel={addModel}
                modelOptions={modelOptions}
                harnessOptionsFor={harnessOptionsFor}
              />
            )}
          </TeamSettings>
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

/** The multi-agent side of thread setup: the auto-mode toggle, the global role
 * table, per-thread leads and peer messaging. The wizard's Models step renders
 * it without children; the aside tab slots its solo controls between the auto
 * toggle and the role table. */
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
  /** Mode-switch controls rendered between the auto toggle and the hint. */
  children?: ReactNode;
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
  children,
}: TeamSettingsProps) {
  return (
    <>
      <AutoModeToggle thread={thread} toggle={toggle} />
      <AutoModelsPicker
        thread={thread}
        setAutoApprovedModels={setAutoApprovedModels}
        harnessInfo={harnessInfo}
      />
      {children}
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

/** The thread's schedule: pick the other threads it waits on and the prompt to
 * run when they finish — or cancel the schedule while it waits. */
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
        </div>
        <div className="setup-waiting">
          <span className="dot pending" />
          <span className="setup-waiting-deps">
            Waiting on {waiting.dependsOn.map(threadTitle).join(", ")}
          </span>
        </div>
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
    schedule([...selected], prompt)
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
        Start this thread automatically once other threads finish. Pick the threads it waits on
        and the prompt to run.
      </p>
      {candidates.length === 0 && (
        <p className="hint">No other threads to wait on yet.</p>
      )}
      {candidates.length > 0 && (
        <div className="schedule-pick">
          {candidates.map((c) => (
            <label key={c.id} className="schedule-pick-row" title={c.title}>
              <input
                type="checkbox"
                checked={selected.has(c.id)}
                onChange={() => toggle(c.id)}
              />
              <span className="schedule-pick-title">{c.title}</span>
              <span className="schedule-pick-state">
                {(c.runningAgents ?? 0) > 0 ? "running" : "idle"}
              </span>
            </label>
          ))}
        </div>
      )}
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
          disabled={busy || selected.size === 0 || prompt.trim() === ""}
          onClick={submit}
        >
          {busy ? "Scheduling…" : "Schedule"}
        </button>
        {error && <span className="err-text">{error}</span>}
      </div>
    </div>
  );
}
