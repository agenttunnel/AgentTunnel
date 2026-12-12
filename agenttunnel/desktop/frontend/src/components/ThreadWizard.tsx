import { useEffect, useRef, useState } from "react";
import type { LeadRuntimeView, ThreadState, ThreadSummary } from "../lib/appTypes";
import { getPref, setPref } from "../lib/prefs";
import {
  exportPresets,
  loadPresets,
  mergePresets,
  parsePresets,
  presetFromThread,
  savePresets,
} from "../lib/presets";
import { saveTextFile } from "../lib/saveFile";
import { MAX_REVIEW_BATCH, parseReviewLinks } from "../lib/reviewBatch";
import { Dropdown, type DropdownOption } from "./Dropdown";
import {
  firstHarness,
  ModeCards,
  PlanPickers,
  RuntimePickers,
  ScheduleSection,
  setupSummary,
  StatusReportsSection,
  TeamSettings,
  threadModeHarness,
  type ModeCard,
  type ThreadSetupProps,
} from "./ThreadSetup";

export type ThreadWizardProps = ThreadSetupProps & {
  /** Pressed in the footer: leaves the wizard and shows the chat. */
  onStart: () => void;
  /** Label for the start button. */
  startLabel: string;
  /** Turns the PR interview on or off, and sets its reviewer count; it needs solo mode on to turn on. */
  setInterview: (on: boolean, agents?: number) => Promise<void>;
  /** Fetches one or more pull or merge request links, each into a review's own
   * worktree. Rejects with the reason when a link cannot be opened. */
  openReview: (urls: string[]) => Promise<void>;
  /** Experimental saved workflows. The pick runs the next message as that
   * workflow's task, the same as the composer's pick. Absent while the
   * workflows setting is off. */
  workflows?: {
    options: DropdownOption[];
    pick: string;
    onPick: (id: string) => void;
    /** Opens the Workflows page, where a new workflow is drawn. */
    onDefine: () => void;
  };
};

/** Saved thread setups (lib/presets.ts), surfaced in the wizard: apply
 * replays the same thread-set calls this page makes, save reads the thread's
 * choices, and the list moves between environments as one JSON file. */
function PresetRow({ thread, setup, setInterview, general }: {
  thread: ThreadState | null;
  setup: ThreadSetupProps;
  setInterview: (on: boolean, agents?: number) => Promise<void>;
  general: boolean;
}) {
  const [list, setList] = useState(loadPresets);
  const [applied, setApplied] = useState("");
  const [saveOpen, setSaveOpen] = useState(false);
  const [name, setName] = useState("");
  const [msg, setMsg] = useState("");
  const [busy, setBusy] = useState(false);
  const fileRef = useRef<HTMLInputElement>(null);

  const options: DropdownOption[] = [
    { value: "", label: list.length ? "Apply a saved setup…" : "No saved setups yet" },
    ...list.map((p): DropdownOption => ({ value: p.id, label: p.name })),
  ];

  /** Replays a preset's choices over the thread, through the setup page's own
   * calls, so each step stays reversible. Mode off first, then the shape on. */
  const apply = async (id: string) => {
    const p = list.find((x) => x.id === id);
    if (!p) return;
    setBusy(true);
    setMsg("");
    try {
      if (general && p.mode === "review") {
        setMsg("PR review needs a project's branch; a General thread has none.");
        return;
      }
      await setup.setSolo(null);
      await setup.setPlan(null);
      await setup.setDesign(null);
      setInterview(false).catch(() => undefined);
      if (p.mode === "design" && p.runtime) await setup.setDesign(p.runtime);
      else if (p.mode === "plan" && p.runtimes) await setup.setPlan(p.runtimes);
      else if (p.mode === "solo" && p.runtime) await setup.setSolo(p.runtime);
      else if (p.mode === "review" && p.runtime) {
        await setup.setSolo(p.runtime);
        await setInterview(true, p.interview ?? 1);
      } else if (p.mode === "team" && p.runtimes) {
        const have = thread?.leadRuntimes?.length ?? 0;
        if (p.runtimes.length > have) await setup.addLead(p.runtimes.length - have);
        for (let i = 0; i < p.runtimes.length; i++) {
          if (p.runtimes[i].harness || p.runtimes[i].model) {
            await setup.setLeadRuntime(i, p.runtimes[i]);
          }
        }
      }
      setApplied(id);
      setMsg(`Applied “${p.name}”.`);
    } catch (e) {
      setMsg(e instanceof Error ? e.message : String(e));
    } finally {
      setBusy(false);
    }
  };

  const save = async () => {
    const trimmed = name.trim();
    if (!trimmed) return;
    const preset = presetFromThread(trimmed, thread ?? {});
    if (!preset) {
      setMsg("Choose a mode or a runtime first; there is nothing to save yet.");
      return;
    }
    const next = [...list.filter((p) => p.name !== trimmed), preset];
    setList(next);
    savePresets(next);
    setSaveOpen(false);
    setName("");
    setMsg(`Saved “${trimmed}”.`);
  };

  const remove = (id: string) => {
    const gone = list.find((p) => p.id === id);
    const next = list.filter((p) => p.id !== id);
    setList(next);
    savePresets(next);
    if (applied === id) setApplied("");
    if (gone) setMsg(`Deleted “${gone.name}”.`);
  };

  const exportAll = async () => {
    if (list.length === 0) {
      setMsg("Nothing to export yet.");
      return;
    }
    try {
      const saved = await saveTextFile("agenttunnel-presets.json", exportPresets(list), "application/json");
      if (saved) setMsg("Exported presets.");
    } catch (e) {
      setMsg(e instanceof Error ? e.message : String(e));
    }
  };

  const importFile = async (file: File | undefined) => {
    if (!file) return;
    setMsg("");
    try {
      const text = await file.text();
      const merged = mergePresets(list, parsePresets(text));
      setList(merged.list);
      savePresets(merged.list);
      setMsg(merged.names.length === 1 ? `Imported “${merged.names[0]}”.` : `Imported ${merged.names.length} presets.`);
    } catch (e) {
      setMsg(e instanceof Error ? e.message : String(e));
    }
  };

  return (
    <div className="wizard-workflow">
      <span className="wizard-reviewers-label">Presets</span>
      <Dropdown
        value={applied}
        options={options}
        disabled={busy}
        onChange={(id) => void apply(id)}
      />
      {applied && (
        <button type="button" onClick={() => remove(applied)} disabled={busy}>
          Delete
        </button>
      )}
      <button type="button" onClick={() => setSaveOpen((v) => !v)} disabled={busy}>
        Save as preset…
      </button>
      <button type="button" onClick={() => void exportAll()} disabled={busy}>
        Export
      </button>
      <button type="button" onClick={() => fileRef.current?.click()} disabled={busy}>
        Import
      </button>
      <input
        ref={fileRef}
        type="file"
        accept="application/json,.json"
        hidden
        onChange={(e) => {
          void importFile(e.target.files?.[0]);
          e.target.value = "";
        }}
      />
      {saveOpen && (
        <span className="wizard-preset-save">
          <input
            autoFocus
            value={name}
            placeholder="Name this setup"
            aria-label="Preset name"
            onChange={(e) => setName(e.target.value)}
            onKeyDown={(e) => {
              if (e.key === "Enter") {
                e.preventDefault();
                void save();
              } else if (e.key === "Escape") {
                e.preventDefault();
                setSaveOpen(false);
              }
            }}
          />
          <button type="button" className="primary" onClick={() => void save()} disabled={!name.trim()}>
            Save
          </button>
        </span>
      )}
      <p className="hint">{msg || "Save this setup once, then start the next thread with it in one pick."}</p>
    </div>
  );
}

/** The mode the user last started a thread with: "team", or the solo runtime. */
const LAST_MODE_KEY = "at.lastThreadMode";

function loadLastSolo(): LeadRuntimeView | null {
  try {
    const v = JSON.parse(getPref(LAST_MODE_KEY) ?? "null") as LeadRuntimeView | "team" | null;
    return v && typeof v === "object" && typeof v.harness === "string" && v.harness ? v : null;
  } catch {
    return null;
  }
}

/** A thread is configured once a runtime is picked or a schedule waits: its own
 * choices then win over the remembered mode. */
function isConfigured(thread: ThreadState | null, summary: ThreadSummary | null): boolean {
  if (summary?.waiting) return true;
  const soloChosen = !!thread?.soloRuntime || !!thread?.planRuntimes?.length || !!thread?.designRuntime;
  const leadTouched = (thread?.leadRuntimes ?? []).some((rt) => rt.harness || rt.model);
  return soloChosen || leadTouched;
}

/** Threads whose remembered mode was already applied. Module-level so a remount
 * of the wizard cannot re-apply it over a pick the user made since. */
const seeded = new Set<string>();

/** The pre-run setup for a new thread: one page of three numbered sections, What
 * (the mode), Who (the runtime), and When (optional). Start sits in the footer
 * with the summary of what it will run. Rendered with key={thread id}. */
export function ThreadWizard({ onStart, startLabel, setInterview, openReview, workflows, ...setup }: ThreadWizardProps) {
  const { settings, thread, summary } = setup;
  const designOn = !!thread?.designRuntime;
  const planOn = !!thread?.planRuntimes?.length;
  const interviewOn = !!thread?.interview;
  const solo = !!thread?.soloRuntime;
  const [reviewText, setReviewText] = useState("");
  const [opening, setOpening] = useState(false);
  const [openError, setOpenError] = useState("");
  // The optional section starts closed. A waiting schedule opens it, and
  // cancelling that schedule leaves it open where the user was.
  const [whenOpen, setWhenOpen] = useState(!!summary?.waiting);
  const linkRef = useRef<HTMLTextAreaElement>(null);
  // PR review needs a project's branch; a General thread has none.
  const general = !!(thread?.general || summary?.general);
  const reviewLinks = parseReviewLinks(reviewText);
  const reviewTooMany = reviewLinks.length > MAX_REVIEW_BATCH;
  const reviewers = thread?.reviewAgents && thread.reviewAgents > 1 ? thread.reviewAgents : 1;
  // A linked review's requests are already opened; the button starts its read.
  const reviewPending = interviewOn && reviewLinks.length > 0 && !thread?.reviewUrl;
  // Implement is the default: no other mode is on. Its Team/Solo choice is the
  // solo runtime, and PR review is solo too, so it is not a separate choice here.
  const implementOn = !designOn && !planOn && !interviewOn;
  // The harness a newly picked mode starts on: the thread's current runtime,
  // else the Orchestrator role's, else the first enabled one. Shared with the
  // mode cards in ThreadSetup, so switching Plan to Design keeps the pick.
  const defaultHarness = firstHarness(threadModeHarness(thread), settings, setup.harnessOptionsFor);

  useEffect(() => {
    if (summary?.waiting) setWhenOpen(true);
  }, [summary?.waiting]);

  // Remember the last choice: a fresh thread opens in the mode the previous one
  // started with. Applied once per thread, through the same RPC a click would use.
  useEffect(() => {
    if (!thread || seeded.has(thread.id)) return;
    seeded.add(thread.id);
    if (isConfigured(thread, summary)) return;
    const last = loadLastSolo();
    if (last && setup.harnessOptionsFor("").some((o) => o.value === last.harness)) {
      setup.setSolo(last).catch(() => undefined);
    }
    // Once per thread; the setup handlers are re-created every render.
  }, [thread?.id]);

  // A link that cannot be opened keeps the user here, with the field focused.
  useEffect(() => {
    if (openError) linkRef.current?.focus();
  }, [openError]);

  const start = async () => {
    if (reviewTooMany) return;
    // A review opened on a link must have the request's head checked out before
    // the first pass reads it; a link that cannot be opened keeps the wizard here.
    if (reviewPending) {
      setOpening(true);
      setOpenError("");
      try {
        await openReview(reviewLinks);
      } catch (e) {
        setOpenError(e instanceof Error ? e.message : String(e));
        return;
      } finally {
        setOpening(false);
      }
    }
    setPref(LAST_MODE_KEY, thread?.soloRuntime ? JSON.stringify(thread.soloRuntime) : JSON.stringify("team"));
    onStart();
  };

  const modeId = designOn ? "design" : planOn ? "plan" : interviewOn ? "review" : "implement";
  const modeCards: ModeCard[] = [
    {
      id: "design",
      title: "Design",
      sub: defaultHarness
        ? "A designer draws the system as diagrams you can edit on a canvas. Nothing is changed."
        : "Needs a provider CLI — none detected yet.",
      disabled: !defaultHarness,
    },
    {
      id: "plan",
      title: "Plan",
      sub: defaultHarness
        ? "Planners read the repo and draft a plan. Nothing is changed."
        : "Needs a provider CLI — none detected yet.",
      disabled: !defaultHarness,
    },
    { id: "implement", title: "Implement", sub: "An orchestrator plans the work and dispatches a team." },
    {
      id: "review",
      title: "PR review",
      sub: "Review a pull request on its own screen: the diff, the findings, and fixes you can hand to threads.",
      disabled: !defaultHarness,
    },
  ];
  const cards = general ? modeCards.filter((c) => c.id !== "review") : modeCards;
  const pickMode = (id: string) => {
    if (id === "design") void setup.setDesign({ harness: defaultHarness });
    else if (id === "plan") void setup.setPlan([{ harness: defaultHarness }]);
    else if (id === "review") {
      void (solo ? Promise.resolve() : setup.setSolo({ harness: defaultHarness })).then(() => setInterview(true));
    } else {
      if (designOn) void setup.setDesign(null);
      if (planOn) void setup.setPlan(null);
      if (interviewOn) void setInterview(false);
    }
  };

  const runtimePickers = (label: string, runtime: LeadRuntimeView | undefined, setRuntime: (rt: LeadRuntimeView) => Promise<void>) => (
    <RuntimePickers
      label={label}
      disabled={!thread}
      runtime={runtime}
      setRuntime={setRuntime}
      refreshModels={setup.refreshModels}
      addModel={setup.addModel}
      modelOptions={setup.modelOptions}
      harnessOptionsFor={setup.harnessOptionsFor}
    />
  );

  return (
    <div className="wizard">
      <header className="wizard-head">
        <h2>Set up this thread</h2>
        <p>Defaults are ready. Start now, or adjust the team first.</p>
      </header>

      <section className="wizard-section">
        <h3 className="wizard-section-head">
          <span className="wizard-step-n">1</span>What are you doing?
        </h3>
        <PresetRow thread={thread} setup={setup} setInterview={setInterview} general={general} />
        <ModeCards label="What are you doing?" cards={cards} value={modeId} onPick={pickMode} />
        {workflows && (
          <div className="wizard-workflow">
            <span className="wizard-reviewers-label">Workflow</span>
            <Dropdown
              value={workflows.pick}
              options={[{ value: "", label: "None — run the thread below" }, ...workflows.options]}
              onChange={workflows.onPick}
            />
            <button type="button" onClick={workflows.onDefine}>
              Define a workflow
            </button>
            <p className="hint">
              {workflows.pick
                ? "Your next message runs as this workflow's task."
                : "Pick a saved workflow to run your next message as its task, or define one."}
            </p>
          </div>
        )}
        {interviewOn && (
          <>
            <label className="wizard-link">
              <span>Pull or merge request links</span>
              <textarea
                ref={linkRef}
                value={thread?.reviewUrl ?? reviewText}
                disabled={opening || !!thread?.reviewUrl}
                rows={Math.min(Math.max(reviewLinks.length, 1), 4)}
                placeholder={"https://github.com/owner/repo/pull/123\nOne link per line, up to 8"}
                spellCheck={false}
                onChange={(e) => {
                  setReviewText(e.target.value);
                  setOpenError("");
                }}
                onKeyDown={(e) => {
                  if (e.key === "Enter" && (e.metaKey || e.ctrlKey)) {
                    e.preventDefault();
                    void start();
                  }
                }}
              />
              {reviewTooMany ? (
                <span className="hint err-text" role="alert">
                  A batch reviews at most {MAX_REVIEW_BATCH} requests. Remove {reviewLinks.length - MAX_REVIEW_BATCH}.
                </span>
              ) : openError ? (
                <span className="hint err-text" role="alert">
                  {openError}
                </span>
              ) : (
                <span className="hint">
                  {reviewLinks.length > 1
                    ? "Each request gets its own review and worktree, fetched from origin. The first one opens here."
                    : "The branch is fetched from origin into a worktree of its own. Leave it empty to review the branch this project is on."}{" "}
                  Press ⌘ Enter to start.
                </span>
              )}
            </label>
            <div className="wizard-reviewers">
              <span className="wizard-reviewers-label">Reviewers</span>
              <div className="view-toggle" role="group" aria-label="Reviewers">
                {[1, 2, 3, 4].map((n) => (
                  <button
                    key={n}
                    type="button"
                    className={reviewers === n ? "primary" : undefined}
                    aria-pressed={reviewers === n}
                    disabled={opening}
                    onClick={() => reviewers !== n && void setInterview(true, n)}
                  >
                    {n}
                  </button>
                ))}
              </div>
              <p className="hint">
                {reviewers > 1
                  ? `${reviewers} reviewers read the change in parallel, then the reviewer merges their notes into one set of findings.`
                  : "One reviewer reads the change. Set more to have several read it in parallel first."}
              </p>
            </div>
          </>
        )}
      </section>

      <section className="wizard-section">
        <h3 className="wizard-section-head">
          <span className="wizard-step-n">2</span>Who runs it?
        </h3>
        {!settings && <p className="hint">Loading roles…</p>}
        {settings && implementOn && (
          <>
            <ModeCards
              label="Who runs it"
              cards={[
                { id: "team", title: "Multi-model", sub: "An orchestrator plans the work and dispatches a team." },
                {
                  id: "solo",
                  title: "Solo",
                  sub: "One agent runs the whole turn.",
                  disabled: !defaultHarness,
                },
              ]}
              value={solo ? "solo" : "team"}
              onPick={(id) => {
                if (id === "solo") void setup.setSolo({ harness: defaultHarness });
                else void setup.setSolo(null);
              }}
            />
            {solo
              ? runtimePickers("Solo", thread?.soloRuntime, setup.setSolo)
              : (
                <TeamSettings
                  settings={settings}
                  thread={thread}
                  toggle={setup.toggle}
                  addLead={setup.addLead}
                  addingLead={setup.addingLead}
                  setLeadRuntime={setup.setLeadRuntime}
                  setAutoApprovedModels={setup.setAutoApprovedModels}
                  harnessInfo={setup.harnessInfo}
                  updateRole={setup.updateRole}
                  persistRole={setup.persistRole}
                  refreshModels={setup.refreshModels}
                  addModel={setup.addModel}
                  modelOptions={setup.modelOptions}
                  harnessOptionsFor={setup.harnessOptionsFor}
                  toggleRoleEnabled={setup.toggleRoleEnabled}
                />
              )}
          </>
        )}
        {settings && designOn && runtimePickers("Designer", thread?.designRuntime, setup.setDesign)}
        {settings && planOn && (
          <PlanPickers
            thread={thread}
            setPlan={setup.setPlan}
            refreshModels={setup.refreshModels}
            addModel={setup.addModel}
            modelOptions={setup.modelOptions}
            harnessOptionsFor={setup.harnessOptionsFor}
          />
        )}
        {settings && interviewOn && runtimePickers("Solo", thread?.soloRuntime, setup.setSolo)}
      </section>

      <details
        className="wizard-section wizard-when"
        open={whenOpen}
        onToggle={(e) => setWhenOpen(e.currentTarget.open)}
      >
        <summary className="wizard-section-head">
          <span className="wizard-step-n">3</span>When <span className="wizard-optional">optional</span>
        </summary>
        {!settings && <p className="hint">Loading roles…</p>}
        {settings && (
          <>
            <StatusReportsSection thread={thread} setStatusPeriod={setup.setStatusPeriod} />
            {summary && !summary.parentThreadId ? (
              <ScheduleSection
                summary={summary}
                candidates={setup.scheduleCandidates}
                threadTitle={setup.threadTitle}
                schedule={setup.schedule}
                unschedule={setup.unschedule}
              />
            ) : (
              <p className="hint">Subthreads run when their parent dispatches them — they can't be scheduled.</p>
            )}
          </>
        )}
      </details>

      <div className="wizard-foot">
        <span className="wizard-summary">
          {workflows?.pick
            ? `Workflow · ${workflows.options.find((o) => o.value === workflows.pick)?.label ?? ""}`
            : setupSummary(thread)}
        </span>
        <button type="button" className="primary wizard-start" disabled={opening} onClick={() => void start()}>
          {opening ? "Fetching the request..." : startLabel}
        </button>
      </div>
    </div>
  );
}
