// The settings sheet. It owns its form: the environment fields live in
// settingsForm, so typing re-renders the sheet alone, and App's loadSettings
// refills them without holding them as state. Daemon settings and the
// harness list stay with App, which other panels read too.

import { memo, useEffect, useRef, useState } from "react";
import type {
  DependencyView,
  HarnessInfo,
  LeadRuntimeView,
  RoleConfigView,
  SettingsView,
} from "../lib/appTypes";
import type { Rpc } from "../lib/rpc";
import { createStore, useStoreField } from "../lib/store";
import { switchProps } from "../lib/switchProps";
import { THEMES, applyTheme, loadTheme, onRemoteTheme, type ThemeId } from "../lib/themes";
import { MINIMAL_MODULES, setMinimal, setMinimalModule, useMinimal } from "../lib/minimal";
import { setVimMode, useVimMode } from "../lib/vimMode";
import { ApprovedModelsPicker } from "./ApprovedModelsPicker";
import { AutopilotSection } from "./AutopilotSection";
import { BrowserNotifyToggle } from "./BrowserNotifyToggle";
import { Dropdown, type DropdownOption } from "./Dropdown";
import { ThinkingPicker } from "./ThinkingPicker";
import { useEscapeClose } from "../lib/escape";
import { useDialogFocus } from "../lib/dialogFocus";

/** The sheet's form fields and notices. App writes them (loadSettings,
 * refreshModels, any saved setting); only the sheet reads them. */
export const settingsForm = createStore({
  workdir: "",
  approvedByHarness: {} as Record<string, string[]>,
  staleAfter: "30",
  saved: false,
  modelsNotice: null as string | null,
  envError: null as string | null,
  // Read again on every open; the last answer shows meanwhile.
  appVersion: null as string | null,
  deps: null as DependencyView[] | null,
  depsError: null as string | null,
});

/** True while the person is typing in the sheet. A refill from another
 * client's change waits, so it never overwrites a field mid-edit. */
export function settingsFieldFocused(): boolean {
  const el = document.activeElement;
  return (el instanceof HTMLInputElement || el instanceof HTMLTextAreaElement) && el.closest(".sheet") !== null;
}

/** Refills the form from the daemon's settings. */
export function fillSettingsForm(s: SettingsView) {
  settingsForm.setter("workdir")(s.workdir ?? "");
  settingsForm.setter("approvedByHarness")(s.approvedByHarness ?? {});
  settingsForm.setter("staleAfter")(String(s.staleAfterMinutes ?? 30));
}

export const setModelsNotice = settingsForm.setter("modelsNotice");

/** Shows "Saved" in the sheet's head for a moment. */
export function flashSaved() {
  settingsForm.setter("saved")(true);
  window.setTimeout(() => settingsForm.setter("saved")(false), 1500);
}

const setWorkdirInput = settingsForm.setter("workdir");
const setApprovedByHarness = settingsForm.setter("approvedByHarness");
const setStaleAfterInput = settingsForm.setter("staleAfter");
const setEnvError = settingsForm.setter("envError");
const setAppVersion = settingsForm.setter("appVersion");
const setDeps = settingsForm.setter("deps");
const setDepsError = settingsForm.setter("depsError");

export const SettingsSheet = memo(function SettingsSheet({
  rpc,
  settings,
  harnesses,
  loadHarnesses,
  attached,
  keepRunning,
  onToggleKeepRunning,
  island,
  onToggleIsland,
  onSaveThreadDefaults,
  onClose,
  harnessOptionsFor,
  modelOptions,
  refreshModels,
  addModel,
  updateRole,
  persistRole,
  saveSettings,
}: {
  rpc: Rpc | null;
  settings: SettingsView;
  harnesses: HarnessInfo;
  loadHarnesses: () => Promise<void>;
  /** The window attached to a daemon it did not start: no keep-running switch. */
  attached: boolean;
  keepRunning: boolean;
  onToggleKeepRunning: (enabled: boolean) => void;
  /** The saved status island flag; null where the shell has no island. */
  island: boolean | null;
  onToggleIsland: (enabled: boolean) => void;
  onSaveThreadDefaults: () => void;
  onClose: () => void;
  harnessOptionsFor: (current: string) => DropdownOption[];
  modelOptions: (harness: string, current: string) => DropdownOption[];
  refreshModels: (harness: string) => Promise<void>;
  addModel: (harness: string, model: string) => Promise<void>;
  updateRole: (id: string, patch: Partial<RoleConfigView>) => void;
  persistRole: (row: RoleConfigView) => Promise<void>;
  /** Writes a settings patch. */
  saveSettings: (patch: object) => Promise<SettingsView>;
}) {
  const workdirInput = useStoreField(settingsForm, "workdir");
  const approvedByHarness = useStoreField(settingsForm, "approvedByHarness");
  const staleAfterInput = useStoreField(settingsForm, "staleAfter");
  const saved = useStoreField(settingsForm, "saved");
  const modelsNotice = useStoreField(settingsForm, "modelsNotice");
  const envError = useStoreField(settingsForm, "envError");
  // Appearance is shared by every client of this daemon through the prefs store.
  const [theme, setTheme] = useState<ThemeId>(loadTheme);
  useEffect(() => onRemoteTheme(setTheme), []);
  const appVersion = useStoreField(settingsForm, "appVersion");
  const deps = useStoreField(settingsForm, "deps");
  const depsError = useStoreField(settingsForm, "depsError");
  const [depsBusy, setDepsBusy] = useState(false);
  const vim = useVimMode();
  const [query, setQuery] = useState("");
  const [noMatch, setNoMatch] = useState(false);
  const bodyRef = useRef<HTMLDivElement>(null);

  // Sections the query does not match are hidden in place: each one keeps its
  // own state, and React never re-renders them just to filter.
  useEffect(() => {
    const body = bodyRef.current;
    if (!body) return;
    const needle = query.trim().toLowerCase();
    let shown = 0;
    for (const section of Array.from(body.querySelectorAll<HTMLElement>(":scope > section"))) {
      const match = !needle || (section.textContent ?? "").toLowerCase().includes(needle);
      section.hidden = !match;
      if (match) shown++;
    }
    setNoMatch(shown === 0);
  }, [query, settings]);

  const pickTheme = (id: ThemeId) => {
    setTheme(id);
    applyTheme(id);
  };

  const loadDeps = async () => {
    if (!rpc) return;
    setDepsBusy(true);
    try {
      setDeps(await rpc.call<DependencyView[]>("deps.check"));
      setDepsError(null);
    } catch (e) {
      setDepsError(e instanceof Error ? e.message : String(e));
    } finally {
      setDepsBusy(false);
    }
  };

  // The version and the forge CLIs are read each time the sheet opens.
  useEffect(() => {
    if (!rpc) return;
    rpc
      .call<{ version?: string }>("app.info")
      .then((info) => setAppVersion(info?.version || "dev"))
      .catch(() => setAppVersion("dev"));
    loadDeps().catch(() => undefined);
  }, [rpc]);

  const enabledHarnesses = harnesses.enabled ?? harnesses.all;
  const isHarnessEnabled = (h: string) => enabledHarnesses.includes(h);
  const leadSettings = settings.lead ?? {};
  const orchestratorRole = settings.roles.find((r) => r.id === "orchestrator");
  const leadHarness = leadSettings.harness || orchestratorRole?.harness || "";
  // An empty list is the common first run (no catalog is shipped), so say what to do.
  const modelFootNote = (harness: string) =>
    (harnesses.models?.[harness] ?? []).length === 0
      ? "No models yet. Use Add model to add one."
      : "Discovered from the harness CLI";

  const saveEnv = async () => {
    if (!rpc) return;
    // The daemon decodes staleAfterMinutes as an integer, so send a number, not
    // the input's string — a string rejects the whole patch and saves nothing.
    const minutes = Number(staleAfterInput);
    if (!Number.isFinite(minutes) || minutes < 1) {
      setEnvError("Stale-after must be a whole number of minutes (1 or more).");
      return;
    }
    try {
      // Auto mode is its own immediate toggle; leaving it out of this patch
      // keeps a slow save from reverting a toggle made while it was in flight.
      await saveSettings({ workdir: workdirInput, approvedByHarness, staleAfterMinutes: Math.round(minutes) });
      setEnvError(null);
    } catch (e) {
      setEnvError(e instanceof Error ? e.message : String(e));
    }
  };

  /** Persists the auto-mode toggle at once, so a later settings save or a
   * concurrent refresh cannot revert it before "Save environment" is pressed. */
  const toggleAutoMode = async () => {
    if (!rpc) return;
    try {
      await saveSettings({ autoMode: !settings.autoMode });
      setEnvError(null);
    } catch (e) {
      setEnvError(e instanceof Error ? e.message : String(e));
    }
  };

  const toggleHarness = async (id: string, enabled: boolean) => {
    if (!rpc) return;
    await saveSettings({ harness: { id, enabled } });
    await loadHarnesses();
  };

  /** Pins the master orchestrator's runtime; empty fields inherit the role. */
  const persistLeadRuntime = async (runtime: LeadRuntimeView) => {
    if (!rpc) return;
    const fields = (r?: { harness?: string; model?: string; variant?: string }) => ({
      harness: r?.harness ?? "",
      model: r?.model ?? "",
      variant: r?.variant ?? "",
    });
    await saveSettings({ lead: fields(runtime) });
  };

  const toggleExperimentalRoles = async (enabled: boolean) => {
    if (!rpc) return;
    await saveSettings({ experimentalRoles: enabled });
  };

  const toggleFluidUI = async (enabled: boolean) => {
    if (!rpc) return;
    await saveSettings({ fluidUI: enabled });
  };

  const toggleWorkflows = async (enabled: boolean) => {
    if (!rpc) return;
    await saveSettings({ workflows: enabled });
  };

  useEscapeClose(onClose);
  const boxRef = useDialogFocus<HTMLDivElement>();
  return (
    <div className="overlay" onClick={onClose}>
      <div className="sheet" role="dialog" aria-modal="true" aria-label="Settings" tabIndex={-1} ref={boxRef} onClick={(e) => e.stopPropagation()}>
        <div className="sheet-head">
          <strong>Settings</strong>
          <div className="sheet-head-right">
            {saved && <span className="saved">Saved</span>}
            <button onClick={onClose}>Close</button>
          </div>
        </div>
        <div className="set-search">
          <input
            type="search"
            placeholder="Search settings"
            aria-label="Search settings"
            value={query}
            onChange={(e) => setQuery(e.target.value)}
          />
        </div>
        <div className="sheet-body" ref={bodyRef}>
          {noMatch && <p className="hint set-none">No settings match “{query.trim()}”.</p>}
          <section className="set-section">
            <h4>Appearance</h4>
            <p className="hint">
              Color theme. The desktop app and every web UI of this daemon share it, and a
              change in one shows in the others right away.
            </p>
            <div className="theme-grid">
              {THEMES.map((t) => (
                <button
                  key={t.id}
                  type="button"
                  className={`theme-card ${theme === t.id ? "on" : ""}`}
                  aria-pressed={theme === t.id}
                  onClick={() => pickTheme(t.id)}
                >
                  <span className="theme-swatch" aria-hidden="true">
                    {t.swatches.map((c, i) => (
                      <span key={`${t.id}-${i}`} style={{ background: c }} />
                    ))}
                  </span>
                  <span className="theme-name">{t.name}</span>
                  <span className="theme-note">{t.note}</span>
                </button>
              ))}
            </div>
          </section>
          <section className="set-section">
            <h4>Editor</h4>
            <p className="hint">
              Vim keybindings in the code editor. Esc returns to normal mode, i inserts, and :w saves.
              The Vim button in the editor's status bar changes the same setting.
            </p>
            <div className={`toggle ${vim ? "on" : ""}`} {...switchProps(vim, () => setVimMode(!vim))}>
              <span className="sw" /> Vim keybindings
            </div>
          </section>
          <MinimalSection />
          <section className="set-section">
            <h4>New thread defaults</h4>
            <p className="hint">
              New threads open with the tab, panels, layout, and council setup saved here. A
              thread you change keeps its own view.
            </p>
            <div className="sheet-actions">
              <button onClick={onSaveThreadDefaults}>Save this view as default</button>
            </div>
          </section>
          {!attached && (
            <section className="set-section">
              <h4>Desktop</h4>
              <p className="hint">
                When this is on, closing the window leaves the daemon (and any running
                turns) alive in the background so <code>at</code> can still reach it.
                Turn it off to stop the daemon with the window.
              </p>
              <div
                className={`toggle ${keepRunning ? "on" : ""}`}
                {...switchProps(keepRunning, () => onToggleKeepRunning(!keepRunning))}
              >
                <span className="sw" /> Keep daemon running after the window closes
              </div>
            </section>
          )}
          {island !== null && (
            <section className="set-section">
              <h4>Status island</h4>
              <p className="hint">
                The pill around the notch that shows running threads and questions waiting on
                you. Changes apply the next time the app starts.
              </p>
              <div
                className={`toggle ${island ? "on" : ""}`}
                {...switchProps(island, () => onToggleIsland(!island))}
              >
                <span className="sw" /> Show the status island in the notch
              </div>
            </section>
          )}
          <BrowserNotifyToggle />
          <section className="set-section">
            <h4>Environment</h4>
            <label className="field">
              <span>Fallback working directory (used when a thread has no project)</span>
              <input
                value={workdirInput}
                onChange={(e) => setWorkdirInput(e.target.value)}
                placeholder="/path/to/your/repo"
              />
            </label>
            <div
              className={`toggle ${settings.autoMode ? "on" : ""}`}
              {...switchProps(settings.autoMode, () => toggleAutoMode())}
              style={{ marginTop: 10 }}
            >
              <span className="sw" /> Auto mode — orchestrator picks each task's model
            </div>
            <div className="field" style={{ marginTop: 12 }}>
              <span>Approved models for auto mode</span>
              <ApprovedModelsPicker
                value={approvedByHarness}
                onChange={setApprovedByHarness}
                models={harnesses.models}
                harnessOrder={harnesses.all}
              />
            </div>
            <label className="field" style={{ marginTop: 12 }}>
              <span>Mark threads stale after this many minutes of inactivity</span>
              <input
                value={staleAfterInput}
                onChange={(e) => setStaleAfterInput(e.target.value)}
                inputMode="numeric"
                placeholder="30"
                style={{ maxWidth: 120 }}
              />
            </label>
            {settings.configPath && (
              <p className="hint">
                Config file: <code>{settings.configPath}</code>
              </p>
            )}
            {envError && <p className="hint warn">{envError}</p>}
            <div className="sheet-actions">
              <button className="primary" onClick={saveEnv}>
                Save environment
              </button>
            </div>
          </section>
          <section className="set-section">
            <h4>Harnesses</h4>
            <p className="hint">Disable a harness to remove it from every role.</p>
            {harnesses.all.map((h) => (
              <div className="harness-row" key={h}>
                <span className="hn">{h}</span>
                <span className={`avail ${harnesses.available.includes(h) ? "detected" : ""}`}>
                  {harnesses.available.includes(h) ? "detected" : "not on PATH"}
                </span>
                <div
                  className={`toggle ${isHarnessEnabled(h) ? "on" : ""}`}
                  {...switchProps(isHarnessEnabled(h), () =>
                    toggleHarness(h, !isHarnessEnabled(h)),
                  )}
                  aria-label={`${isHarnessEnabled(h) ? "Disable" : "Enable"} ${h}`}
                >
                  <span className="sw" />
                </div>
              </div>
            ))}
          </section>

          <section className="set-section">
            <h4>Master orchestrator</h4>
            <p className="hint">
              The team lead runs on this harness and model. Leave it on the Orchestrator role
              to inherit that role's default; each thread can still override its own leads.
            </p>
            <div className="role-edit">
              <span className="rn">Lead agent</span>
              <Dropdown
                value={leadSettings.harness ?? ""}
                options={[
                  {
                    value: "",
                    label: `Orchestrator role (${orchestratorRole?.harness ?? "default"})`,
                  },
                  ...harnessOptionsFor(leadSettings.harness ?? ""),
                ]}
                onChange={(v) => {
                  persistLeadRuntime({ harness: v, model: "", variant: "" }).catch(
                    () => undefined,
                  );
                  if (v) refreshModels(v).catch(() => undefined);
                }}
              />
              <Dropdown
                value={leadSettings.model ?? ""}
                options={modelOptions(leadHarness, leadSettings.model ?? "")}
                searchable
                align="end"
                placeholder="model (default)"
                footNote={modelFootNote(leadHarness)}
                onRefresh={() => leadHarness && refreshModels(leadHarness).catch(() => undefined)}
                addLabel="Add model"
                onAdd={(m) => {
                  addModel(leadHarness, m)
                    .then(() =>
                      persistLeadRuntime({
                        harness: leadSettings.harness ?? "",
                        model: m,
                        variant: leadSettings.variant ?? "",
                      }),
                    )
                    .catch(() => undefined);
                }}
                onChange={(v) =>
                  persistLeadRuntime({
                    harness: leadSettings.harness ?? "",
                    model: v,
                    variant: leadSettings.variant ?? "",
                  }).catch(() => undefined)
                }
              />
              <ThinkingPicker
                harness={leadHarness}
                value={leadSettings.variant ?? ""}
                onChange={(v) =>
                  persistLeadRuntime({
                    harness: leadSettings.harness ?? "",
                    model: leadSettings.model ?? "",
                    variant: v,
                  }).catch(() => undefined)
                }
              />
            </div>
          </section>

          <section className="set-section">
            <h4>Dependencies</h4>
            <p className="hint">
              The forge CLIs the Pull request tab shells out to. Versions are read from the
              tools on PATH.
            </p>
            {depsError && <p className="hint warn">{depsError}</p>}
            {deps === null && !depsError && <p className="hint">Checking…</p>}
            {(deps ?? []).map((d) => (
              <div className="dep-row" key={d.name}>
                <span className="dn">{d.name}</span>
                <span className={`dv ${d.status}`}>
                  {d.status === "missing"
                    ? "not installed"
                    : `${d.version || "unknown version"}${
                        d.status === "ok" ? "" : ` — ${d.minVersion} or newer required`
                      }`}
                </span>
                <span
                  className={`dot ${
                    d.status === "ok" ? "clean" : d.status === "outdated" ? "dirty" : "missing"
                  }`}
                  title={d.status}
                />
              </div>
            ))}
            <div className="sheet-actions">
              <button onClick={() => loadDeps().catch(() => undefined)} disabled={depsBusy}>
                {depsBusy ? "Checking…" : "Recheck"}
              </button>
            </div>
          </section>

          <ReviewRulesSection rpc={rpc} rules={settings.reviewRules ?? ""} saveSettings={saveSettings} />

          <section className="set-section">
            <h4>Experimental</h4>
            <p className="hint">
              Features still being built. Each is off by default and can change or go away
              without notice — turn one on to try it.
            </p>
            <div className="exp-item">
              <div
                className={`toggle ${settings.workflows ? "on" : ""}`}
                {...switchProps(!!settings.workflows, () => toggleWorkflows(!settings.workflows).catch(() => undefined))}
              >
                <span className="sw" /> Build and run workflows
              </div>
              <p className="hint">
                Draw a workflow on a canvas: stages, reviews that loop back, compare nodes that pick or merge
                implementations, human gates, and sources fetched for the agents. Save it, then run it on any
                task. Runs use ordinary threads, so their worktrees and deliverables work as usual.
              </p>
            </div>
            <div className="exp-item">
              <div
                className={`toggle ${settings.fluidUI ? "on" : ""}`}
                {...switchProps(!!settings.fluidUI, () => toggleFluidUI(!settings.fluidUI).catch(() => undefined))}
              >
                <span className="sw" /> Agents can answer with HTML
              </div>
              <p className="hint">
                The orchestrator, its subagents and solo agents may add a live HTML page to their reply
                for charts, timelines and dashboards that markdown cannot show. Pages run sandboxed with
                no network access. Applies from the next turn.
              </p>
            </div>
            <div className="exp-item">
              <div
                className={`toggle ${settings.experimentalRoles ? "on" : ""}`}
                {...switchProps(settings.experimentalRoles, () =>
                  toggleExperimentalRoles(!settings.experimentalRoles).catch(() => undefined),
                )}
              >
                <span className="sw" /> Experimental roles
              </div>
              <p className="hint">
                Roles marked experimental are off by default. Turn this on to dispatch them; configure
                them in the Roles section below.
              </p>
            </div>
            {settings.autopilot && (
              <AutopilotSection
                rpc={rpc}
                saved={settings.autopilot}
                serving={settings.autopilotServe}
                saveSettings={saveSettings}
                onSaved={flashSaved}
                harnessOptionsFor={harnessOptionsFor}
                modelOptions={modelOptions}
                refreshModels={refreshModels}
              />
            )}
          </section>

          <section className="set-section">
            <h4>Roles</h4>
            <p className="hint">
              Each subagent role runs on its own harness and model; the Orchestrator role is the
              master orchestrator above. Changes apply to the next turn. Experimental roles are
              enabled in the Experimental section above.
            </p>
            {modelsNotice && <p className="hint warn">{modelsNotice}</p>}
            {settings.roles
              .filter((r) => r.id !== "orchestrator")
              .map((r) => (
                <div className="role-edit" key={r.id}>
                  <span className="rn">
                    {r.name}
                    {r.experimental && <span className="badge experimental">Experimental</span>}
                  </span>
                  <Dropdown
                    value={r.harness}
                    options={harnessOptionsFor(r.harness)}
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
                    footNote={modelFootNote(r.harness)}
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
                    onChange={(v) => {
                      const row = { ...r, variant: v };
                      updateRole(r.id, { variant: v });
                      persistRole(row).catch(() => undefined);
                    }}
                  />
                </div>
              ))}
          </section>

          <section className="set-section about-section">
            <h4>About</h4>
            <p className="hint">
              AgentTunnel {appVersion ?? "dev"} · Built by Wael Rabah
            </p>
            <p className="hint">
              <a href="https://github.com/WaelRabah">github.com/WaelRabah</a>
            </p>
          </section>
        </div>
      </div>
    </div>
  );
});

/** The minimal-mode switch and, while it is on, the modules it can bring back. */
function MinimalSection() {
  const minimal = useMinimal();
  let group = "";
  return (
    <section className="set-section">
      <h4>Minimal mode</h4>
      <p className="hint">
        Keep only the thread list, the chat, and the composer. Turn modules back on as you need
        them; anything you open on purpose still shows.
      </p>
      <div
        className={`toggle ${minimal.on ? "on" : ""}`}
        {...switchProps(minimal.on, () => setMinimal(!minimal.on))}
      >
        <span className="sw" /> Minimal mode
      </div>
      {minimal.on && (
        <div className="minimal-modules">
          {MINIMAL_MODULES.map((m) => {
            const head = m.group !== group ? m.group : null;
            group = m.group;
            const enabled = minimal.modules.includes(m.id);
            return (
              <div key={m.id}>
                {head && <div className="minimal-group">{head}</div>}
                <div className="minimal-module">
                  <span className="mm-text">
                    <span className="mm-label">{m.label}</span>
                    <span className="mm-note">{m.note}</span>
                  </span>
                  <div
                    className={`toggle ${enabled ? "on" : ""}`}
                    {...switchProps(enabled, () => setMinimalModule(m.id, !enabled))}
                    aria-label={`${enabled ? "Hide" : "Show"} ${m.label}`}
                  >
                    <span className="sw" />
                  </div>
                </div>
              </div>
            );
          })}
        </div>
      )}
    </section>
  );
}

/** Review mode's standing rules: what every reviewer pass holds a change to. */
function ReviewRulesSection({
  rpc,
  rules,
  saveSettings,
}: {
  rpc: Rpc | null;
  rules: string;
  saveSettings: (patch: object) => Promise<SettingsView>;
}) {
  const [draft, setDraft] = useState(rules);
  const [error, setError] = useState<string | null>(null);
  useEffect(() => setDraft(rules), [rules]);
  const save = async () => {
    if (!rpc) return;
    try {
      await saveSettings({ reviewRules: draft });
      setError(null);
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e));
    }
  };
  return (
    <section className="set-section">
      <h4>Review rules</h4>
      <p className="hint">
        Standing rules for review mode. Every reviewer pass holds the change to them and files a
        finding for each one it breaks. One rule per line works best.
      </p>
      <label className="field">
        <span>Rules</span>
        <textarea
          className="review-rules"
          value={draft}
          rows={6}
          maxLength={8000}
          placeholder={"- Every new endpoint has a test.\n- No TODOs without an issue link.\n- Block on anything that writes to user state."}
          onChange={(e) => setDraft(e.target.value)}
        />
      </label>
      {error && <p className="hint warn">{error}</p>}
      <div className="sheet-actions">
        <button disabled={draft.trim() === rules.trim()} onClick={() => void save()}>
          Save review rules
        </button>
      </div>
    </section>
  );
}
