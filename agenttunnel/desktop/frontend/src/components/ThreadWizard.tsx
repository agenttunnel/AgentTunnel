import { useEffect, useRef, useState } from "react";
import type { LeadRuntimeView, ThreadState, ThreadSummary } from "../App";
import { getPref, setPref } from "../lib/prefs";
import { MAX_REVIEW_BATCH, parseReviewLinks } from "../lib/reviewBatch";
import {
  PlanPickers,
  RuntimePickers,
  ScheduleSection,
  StatusReportsSection,
  TeamSettings,
  type ThreadSetupProps,
} from "./ThreadSetup";

export type ThreadWizardProps = ThreadSetupProps & {
  /** Pressed on any step: leaves the wizard and shows the chat. */
  onStart: () => void;
  /** Label for the start button. */
  startLabel: string;
  /** Turns the PR interview on or off, and sets its reviewer count; it needs solo mode on to turn on. */
  setInterview: (on: boolean, agents?: number) => Promise<void>;
  /** Fetches one or more pull or merge request links, each into a review's own
   * worktree. Rejects with the reason when a link cannot be opened. */
  openReview: (urls: string[]) => Promise<void>;
};

type WizardStep = 1 | 2 | 3;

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

/** The opening step comes from what the thread already has persisted: a
 * scheduled thread resumes at Schedule, one with a picked runtime at Models,
 * a fresh one at Mode. The wizard owns no choice state — every control
 * persists immediately through its usual RPC, so a remount loses nothing. */
function initialWizardStep(thread: ThreadState | null, summary: ThreadSummary | null): WizardStep {
  if (summary?.waiting) return 3;
  const soloChosen = !!thread?.soloRuntime || !!thread?.planRuntimes?.length || !!thread?.designRuntime;
  const leadTouched = (thread?.leadRuntimes ?? []).some((rt) => rt.harness || rt.model);
  return soloChosen || leadTouched ? 2 : 1;
}

const STEPS: { step: WizardStep; label: string; sub: string }[] = [
  { step: 1, label: "Mode", sub: "Design, plan, implement or PR review" },
  { step: 2, label: "Models", sub: "Who runs it" },
  { step: 3, label: "Schedule", sub: "Optional" },
];

/** The pre-run setup for a new thread: a centered Mode → Models → Schedule
 * flow whose defaults are ready, so Start works from any step. A fresh thread
 * starts in the mode the user last started with. Rendered with key={thread id}
 * so switching threads re-derives the step. */
export function ThreadWizard({ onStart, startLabel, setInterview, openReview, ...setup }: ThreadWizardProps) {
  const { settings, thread, summary } = setup;
  const [step, setStep] = useState<WizardStep>(() => initialWizardStep(thread, summary));
  const planOn = !!thread?.planRuntimes?.length;
  const designOn = !!thread?.designRuntime;
  const [reviewText, setReviewText] = useState("");
  const [opening, setOpening] = useState(false);
  const [openError, setOpenError] = useState("");
  const interviewOn = !!thread?.interview;
  // PR review needs a project's branch; a General thread has none.
  const general = !!(thread?.general || summary?.general);
  const reviewLinks = parseReviewLinks(reviewText);
  const reviewTooMany = reviewLinks.length > MAX_REVIEW_BATCH;
  const reviewers = thread?.reviewAgents && thread.reviewAgents > 1 ? thread.reviewAgents : 1;
  // A linked review's requests are already opened; the button starts its read.
  const reviewPending = interviewOn && reviewLinks.length > 0 && !thread?.reviewUrl;
  const solo = !!thread?.soloRuntime;
  // Implement is the default: no other mode is on. Its Team/Solo choice is the
  // solo runtime, and PR review is solo too, so it is not a separate choice here.
  const implementOn = !designOn && !planOn && !interviewOn;
  // Mirrors ThreadSetup's solo toggle: pinning solo on needs a harness — the
  // thread's current one, else the Orchestrator role's, else the first found.
  const orchHarness = settings?.roles.find((r) => r.id === "orchestrator")?.harness ?? "";
  const firstSoloHarness =
    (thread?.soloRuntime?.harness ?? "") || orchHarness || setup.harnessOptionsFor("")[0]?.value || "";

  // Remember the last choice: a fresh thread opens in the mode the previous
  // one started with. Applied once, through the same RPC a click would use.
  const applied = useRef(false);
  useEffect(() => {
    if (applied.current || !thread || initialWizardStep(thread, summary) !== 1 || thread.soloRuntime || planOn) return;
    applied.current = true;
    const last = loadLastSolo();
    if (last && setup.harnessOptionsFor("").some((o) => o.value === last.harness)) {
      setup.setSolo(last).catch(() => undefined);
    }
    // Once per mounted thread; the setup handlers are re-created every render.
  }, [thread?.id]);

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
        setStep(1);
        return;
      } finally {
        setOpening(false);
      }
    }
    setPref(LAST_MODE_KEY, thread?.soloRuntime ? JSON.stringify(thread.soloRuntime) : JSON.stringify("team"));
    onStart();
  };

  return (
    <div className="wizard">
      <header className="wizard-head">
        <h2>Set up this thread</h2>
        <p>Defaults are ready. Start now, or adjust the team first.</p>
      </header>

      <ol className="wizard-steps" aria-label="Setup steps">
        {STEPS.map(({ step: n, label, sub }) => (
          <li key={n}>
            <button
              type="button"
              className={`wizard-step${step === n ? " on" : ""}${step > n ? " done" : ""}`}
              aria-current={step === n ? "step" : undefined}
              onClick={() => setStep(n)}
            >
              <span className="wizard-step-n">{n}</span>
              <span className="wizard-step-text">
                <span className="wizard-step-label">{label}</span>
                <span className="wizard-step-sub">{sub}</span>
              </span>
            </button>
          </li>
        ))}
      </ol>

      <div className="wizard-body">
        {step === 1 && (
          <div className="setup-mode-cards">
            <button
              type="button"
              className={`setup-mode-card${designOn ? " on" : ""}`}
              aria-pressed={designOn}
              disabled={!firstSoloHarness}
              title={firstSoloHarness ? undefined : "No harness available yet"}
              onClick={() => !designOn && firstSoloHarness && void setup.setDesign({ harness: firstSoloHarness })}
            >
              <span className="setup-mode-title">Design</span>
              <span className="setup-mode-sub">
                {firstSoloHarness
                  ? "A designer draws the system as diagrams you can edit on a canvas. Nothing is changed."
                  : "Needs a provider CLI — none detected yet."}
              </span>
            </button>
            <button
              type="button"
              className={`setup-mode-card${planOn ? " on" : ""}`}
              aria-pressed={planOn}
              disabled={!firstSoloHarness}
              title={firstSoloHarness ? undefined : "No harness available yet"}
              onClick={() => !planOn && firstSoloHarness && setup.setPlan([{ harness: firstSoloHarness }])}
            >
              <span className="setup-mode-title">Plan</span>
              <span className="setup-mode-sub">
                {firstSoloHarness
                  ? "Planners read the repo and draft a plan. Nothing is changed."
                  : "Needs a provider CLI — none detected yet."}
              </span>
            </button>
            <button
              type="button"
              className={`setup-mode-card${implementOn ? " on" : ""}`}
              aria-pressed={implementOn}
              onClick={() => {
                if (designOn) void setup.setDesign(null);
                if (planOn) void setup.setPlan(null);
                if (interviewOn) void setInterview(false);
              }}
            >
              <span className="setup-mode-title">Implement</span>
              <span className="setup-mode-sub">An orchestrator plans the work and dispatches a team.</span>
            </button>
            {!general && (
              <button
                type="button"
                className={`setup-mode-card${interviewOn ? " on" : ""}`}
                aria-pressed={interviewOn}
                disabled={!firstSoloHarness}
                title={firstSoloHarness ? undefined : "No harness available yet"}
                onClick={() => {
                  if (interviewOn || !firstSoloHarness) return;
                  void (solo ? Promise.resolve() : setup.setSolo({ harness: firstSoloHarness })).then(() => setInterview(true));
                }}
              >
                <span className="setup-mode-title">PR review</span>
                <span className="setup-mode-sub">
                  Review a pull request on its own screen: the diff, the findings, and fixes you can hand to threads.
                </span>
              </button>
            )}
          </div>
        )}
        {step === 1 && implementOn && (
          <div className="wizard-implement">
            <div className="view-toggle" role="group" aria-label="Implement with">
              <button
                type="button"
                className={!solo ? "primary" : undefined}
                aria-pressed={!solo}
                onClick={() => solo && void setup.setSolo(null)}
              >
                Team
              </button>
              <button
                type="button"
                className={solo ? "primary" : undefined}
                aria-pressed={solo}
                disabled={!firstSoloHarness}
                title={firstSoloHarness ? undefined : "No harness available yet"}
                onClick={() => !solo && firstSoloHarness && void setup.setSolo({ harness: firstSoloHarness })}
              >
                Solo
              </button>
            </div>
            <p className="hint">
              {solo
                ? `One agent runs the whole turn on ${thread?.soloRuntime?.harness || firstSoloHarness}.`
                : "An orchestrator plans the work and dispatches a team."}
            </p>
          </div>
        )}
        {step === 1 && interviewOn && (
          <>
            <label className="wizard-link">
              <span>Pull or merge request links</span>
              <textarea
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

        {step === 2 && !settings && <p className="hint">Loading roles…</p>}
        {step === 2 && settings && solo && (
          <>
            <RuntimePickers
              label="Solo"
              disabled={!thread}
              runtime={thread?.soloRuntime}
              setRuntime={setup.setSolo}
              refreshModels={setup.refreshModels}
              addModel={setup.addModel}
              modelOptions={setup.modelOptions}
              harnessOptionsFor={setup.harnessOptionsFor}
            />
            <p className="hint">
              {interviewOn
                ? "One agent reads the PR and answers as it. Switch modes in step 1."
                : "One agent runs the whole turn. Switch modes in step 1."}
            </p>
          </>
        )}
        {step === 2 && settings && designOn && (
          <>
            <RuntimePickers
              label="Designer"
              disabled={!thread}
              runtime={thread?.designRuntime}
              setRuntime={setup.setDesign}
              refreshModels={setup.refreshModels}
              addModel={setup.addModel}
              modelOptions={setup.modelOptions}
              harnessOptionsFor={setup.harnessOptionsFor}
            />
            <p className="hint">The designer reads the repo and draws. Switch modes in step 1.</p>
          </>
        )}
        {step === 2 && settings && planOn && (
          <PlanPickers
            thread={thread}
            setPlan={setup.setPlan}
            refreshModels={setup.refreshModels}
            addModel={setup.addModel}
            modelOptions={setup.modelOptions}
            harnessOptionsFor={setup.harnessOptionsFor}
          />
        )}
        {step === 2 && settings && implementOn && !solo && (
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

        {step === 3 && !settings && <p className="hint">Loading roles…</p>}
        {step === 3 && settings && (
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
              <p className="hint">
                Subthreads run when their parent dispatches them — they can't be scheduled.
              </p>
            )}
          </>
        )}
      </div>

      <div className="setup-wizard-footer wizard-foot">
        {step > 1 && (
          <button type="button" className="setup-back" onClick={() => setStep((step - 1) as WizardStep)}>
            Back
          </button>
        )}
        {step < 3 && (
          <button type="button" className="wizard-next" onClick={() => setStep((step + 1) as WizardStep)}>
            Next: {STEPS[step].label}
          </button>
        )}
        <button type="button" className="primary wizard-start" disabled={opening || reviewTooMany} onClick={() => void start()}>
          {opening
            ? reviewLinks.length > 1
              ? "Fetching the requests..."
              : "Fetching the request..."
            : reviewPending && reviewLinks.length > 1
              ? `Review ${reviewLinks.length} requests...`
              : startLabel}
        </button>
      </div>
    </div>
  );
}
