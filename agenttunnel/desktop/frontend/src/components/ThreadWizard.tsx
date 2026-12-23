import { useEffect, useRef, useState } from "react";
import type { LeadRuntimeView, ThreadState, ThreadSummary } from "../lib/appTypes";
import { getPref, setPref } from "../lib/prefs";
import { MAX_REVIEW_REQUESTS, parseReviewLinks, reviewRun } from "../lib/reviewBatch";
import { useStoreField } from "../lib/store";
import { Dropdown, type DropdownOption } from "./Dropdown";
import {
  DesignersStepper,
  firstHarness,
  ModeCards,
  PlanPickers,
  RuntimePickers,
  ScheduleButton,
  ScheduleSection,
  setupSummary,
  StatusReportsSection,
  TeamSettings,
  ThreadAutopilotModels,
  threadModeHarness,
  useSchedule,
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
  /** Turns Autopilot on or off for this thread alone; off keeps the picked runtime. */
  setAutopilot: (on: boolean) => Promise<void>;
  /** Fetches one or more pull or merge request links, each into a review's own
   * worktree. Rejects with the reason when a link cannot be opened. */
  openReview: (urls: string[]) => Promise<void>;
  /** Shows every project's open requests to pick from, as another way to fill this review. */
  onBrowse: () => void;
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

/** The mode the user last started a thread with: "team", or the solo runtime. */
const LAST_MODE_KEY = "at.lastThreadMode";

export function loadLastSolo(): LeadRuntimeView | null {
  try {
    const v = JSON.parse(getPref(LAST_MODE_KEY) ?? "null") as LeadRuntimeView | "team" | null;
    return v && typeof v === "object" && typeof v.harness === "string" && v.harness ? v : null;
  } catch {
    return null;
  }
}

/** Keeps the started mode for the next new thread. */
export function rememberMode(solo: LeadRuntimeView | undefined): void {
  setPref(LAST_MODE_KEY, JSON.stringify(solo ?? "team"));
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
export function ThreadWizard({ onStart, startLabel, setInterview, setAutopilot, openReview, onBrowse, workflows, ...setup }: ThreadWizardProps) {
  const { settings, thread, summary } = setup;
  // A thread starts on Autopilot; it follows the environment setting until opted out.
  const autopilotMode = settings?.autopilot?.mode ?? "off";
  const autopilotOn = !thread?.autopilotOff;
  const designOn = !!thread?.designRuntime;
  const planOn = !!thread?.planRuntimes?.length;
  const interviewOn = !!thread?.interview;
  const solo = !!thread?.soloRuntime;
  const [reviewText, setReviewText] = useState("");
  const [opening, setOpening] = useState(false);
  const [openError, setOpenError] = useState("");
  // When sits beside the choices on wide windows, so it starts open; the user can
  // fold it away and the choice sticks.
  const [whenOpen, setWhenOpen] = useState(true);
  // The schedule's picks, prompt and single action, shown in the footer.
  const sched = useSchedule({
    summary,
    candidates: setup.scheduleCandidates,
    schedule: setup.schedule,
    unschedule: setup.unschedule,
  });
  const linkRef = useRef<HTMLTextAreaElement>(null);
  // Requests picked from the list are being checked out onto this thread.
  const run = useStoreField(reviewRun, "run");
  const filling = !!thread && run.filling === thread.id;
  // PR review needs a project's branch; a General thread has none.
  const general = !!(thread?.general || summary?.general);
  const reviewLinks = parseReviewLinks(reviewText);
  const reviewTooMany = reviewLinks.length > MAX_REVIEW_REQUESTS;
  // Once opened, the field lists every PR the review covers, first one first.
  const openedLinks = thread?.reviewUrl ? [thread.reviewUrl, ...(thread.checkouts ?? []).map((c) => c.url)] : null;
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
    if (reviewTooMany || filling) return;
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
    rememberMode(thread?.soloRuntime);
    onStart();
  };

  const modeId = designOn ? "design" : planOn ? "plan" : interviewOn ? "review" : "implement";
  const modeCards: ModeCard[] = [
    {
      id: "design",
      title: "Design",
      sub: defaultHarness
        ? "Designers draw the system as diagrams you can edit on a canvas. Nothing is changed."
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
      harnessInfo={setup.harnessInfo}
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
                value={openedLinks ? openedLinks.join("\n") : reviewText}
                disabled={opening || filling || !!thread?.reviewUrl}
                rows={Math.min(Math.max(openedLinks?.length ?? reviewLinks.length, 1), 4)}
                placeholder={`https://github.com/owner/repo/pull/123\nOne link per line, up to ${MAX_REVIEW_REQUESTS}`}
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
                  A review covers at most {MAX_REVIEW_REQUESTS} requests. Remove {reviewLinks.length - MAX_REVIEW_REQUESTS}.
                </span>
              ) : openError ? (
                <span className="hint err-text" role="alert">
                  {openError}
                </span>
              ) : (
                <span className="hint">
                  {reviewLinks.length > 1
                    ? "The requests are reviewed together in this one thread, each in a worktree of its own, fetched from origin. Findings name their PR, and fixes can cover several."
                    : "The branch is fetched from origin into a worktree of its own. Leave it empty to review the branch this project is on."}{" "}
                  Press ⌘ Enter to start.
                </span>
              )}
            </label>
            <div className="wizard-browse">
              <button type="button" onClick={onBrowse} disabled={opening || (!!thread?.reviewUrl && !filling)}>
                Browse open requests
              </button>
            </div>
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
                  toggleRoleEnabled={setup.toggleRoleEnabled}
                />
              )}
            <div className="wizard-autopilot">
              <span className="wizard-reviewers-label">AutoPilot</span>
              {autopilotMode === "off" ? (
                <p className="hint">AutoPilot is off in Settings. Turn it on under Settings → Autopilot to let it pick for this thread.</p>
              ) : (
                <>
                  <div className="view-toggle" role="group" aria-label="AutoPilot">
                    <button
                      type="button"
                      className={autopilotOn ? "primary" : undefined}
                      aria-pressed={autopilotOn}
                      disabled={!thread}
                      onClick={() => !autopilotOn && void setAutopilot(true)}
                    >
                      On
                    </button>
                    <button
                      type="button"
                      className={autopilotOn ? undefined : "primary"}
                      aria-pressed={!autopilotOn}
                      disabled={!thread}
                      onClick={() => autopilotOn && void setAutopilot(false)}
                    >
                      Off
                    </button>
                  </div>
                  <p className="hint">
                    {!autopilotOn
                      ? "This thread runs on the runtime you pick, every turn."
                      : autopilotMode === "shadow"
                        ? "AutoPilot only notes what it would pick for this thread."
                        : interviewOn
                          ? "AutoPilot picks the reviewer's model for this review's first turn."
                          : "AutoPilot picks the flow and model for this thread's turns."}
                  </p>
                </>
              )}
            </div>
          </>
        )}
        {settings && designOn && (
          <>
            {runtimePickers("Designer", thread?.designRuntime, (rt) =>
              setup.setDesign(rt, thread?.designers),
            )}
            <DesignersStepper
              count={thread?.designers ?? 1}
              disabled={!thread}
              onCount={(n) => thread?.designRuntime && void setup.setDesign(thread.designRuntime, n)}
            />
          </>
        )}
        {settings && planOn && (
          <PlanPickers
            thread={thread}
            setPlan={setup.setPlan}
            refreshModels={setup.refreshModels}
            addModel={setup.addModel}
            harnessInfo={setup.harnessInfo}
          />
        )}
        {settings && interviewOn && runtimePickers("Solo", thread?.soloRuntime, setup.setSolo)}
        <ThreadAutopilotModels
          settings={settings}
          thread={thread}
          setThreadAutopilotModels={setup.setThreadAutopilotModels}
          harnessInfo={setup.harnessInfo}
        />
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
              <ScheduleSection summary={summary} threadTitle={setup.threadTitle} draft={sched} />
            ) : (
              <p className="hint">Subthreads run when their parent dispatches them — they can't be scheduled.</p>
            )}
          </>
        )}
      </details>

      {/* One footer button: it starts the thread, or it is the schedule's action
       * while threads are picked or a schedule waits. */}
      <div className="wizard-foot">
        <span className="wizard-summary">
          {sched.action?.primary
            ? `Starts after ${sched.chosen.length} running ${sched.chosen.length === 1 ? "thread" : "threads"}`
            : workflows?.pick
              ? `Workflow · ${workflows.options.find((o) => o.value === workflows.pick)?.label ?? ""}`
              : setupSummary(thread)}
        </span>
        {sched.action && !filling ? (
          <ScheduleButton action={sched.action} className="wizard-start" />
        ) : (
          <button type="button" className="primary wizard-start" disabled={opening || filling} onClick={() => void start()}>
            {opening || filling ? "Fetching the request..." : startLabel}
          </button>
        )}
      </div>
    </div>
  );
}
