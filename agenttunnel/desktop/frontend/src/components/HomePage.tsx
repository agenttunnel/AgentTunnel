import { memo, useCallback, useEffect, useMemo, useRef, useState, type ReactNode } from "react";
import type { Project, ThreadSummary } from "../lib/appTypes";
import { getMasterSummary, type MasterSummary } from "../lib/master";
import type { Rpc } from "../lib/rpc";
import { homeInsights } from "../lib/home";
import { GENERAL_ID, GENERAL_PROJECT, placeOf } from "../lib/threads";
import { MOD } from "../lib/navKeys";
import { defaultNewThreadProject } from "./SuperView";
import { HomeArt } from "./HomeArt";
import { Markdown } from "./Markdown";
import { ThreadAge } from "./ThreadClock";

type HomeRowProps = { t: ThreadSummary; project?: string; onOpen: (t: ThreadSummary) => void };

const HomeRow = memo(function HomeRow({ t, project, onOpen }: HomeRowProps) {
  const asks = t.pendingQuestions ?? 0;
  const running = t.runningAgents ?? 0;
  const dot = running > 0 ? "running" : asks > 0 ? "asking" : "";
  return (
    <button type="button" className="home-row" onClick={() => onOpen(t)} title={t.firstPrompt || t.title}>
      <span className={`row-dot ${dot}`} aria-hidden="true" />
      <span className="home-row-title">{t.title || "Untitled thread"}</span>
      {project && <span className="home-row-project">{project}</span>}
      {asks > 0 && <span className="super-state ask">? {asks}</span>}
      {running > 0 && <span className="super-state run">{running} running</span>}
      <ThreadAge at={t.updatedAt} />
    </button>
  );
});

function Block({ title, rows, names, onOpen, empty, className = "" }: {
  title: string;
  rows: ThreadSummary[];
  names: Map<string, string>;
  onOpen: (t: ThreadSummary) => void;
  /** Shown in a dashed box when there are no rows; empty string hides the block. */
  empty: string;
  className?: string;
}) {
  return (
    <section className={`home-card ${className}`}>
      <h3 className="home-block-title">
        {title}
        {rows.length > 0 && <span className="home-block-count">{rows.length}</span>}
      </h3>
      {rows.length === 0 && empty && <p className="home-empty">{empty}</p>}
      {rows.map((t) => (
        <HomeRow key={t.id} t={t} project={names.get(placeOf(t) ?? "")} onOpen={onOpen} />
      ))}
    </section>
  );
}

/** The summary is one model call, so a copy is reused this long before Home asks again. */
const SUMMARY_TTL_MS = 10 * 60_000;

/** The last summary per daemon connection, so remounting Home does not re-ask the model. */
let summaryCache: { rpc: Rpc; value: MasterSummary; at: number } | null = null;

function freshSummary(rpc: Rpc | null): MasterSummary | null {
  if (!rpc || summaryCache?.rpc !== rpc) return null;
  return Date.now() - summaryCache.at < SUMMARY_TTL_MS ? summaryCache.value : null;
}

function clockOf(at: string): string {
  const d = new Date(at);
  return Number.isNaN(d.getTime()) ? "" : d.toLocaleTimeString([], { hour: "2-digit", minute: "2-digit" });
}

/**
 * HomeSummary is the master orchestrator's digest of this business week. The
 * previous summary stays on screen while a refresh runs, and a failure is
 * shown as a failure rather than as an empty week.
 */
function HomeSummary({ rpc }: { rpc: Rpc | null }) {
  const [value, setValue] = useState<MasterSummary | null>(() => freshSummary(rpc));
  const [pending, setPending] = useState(() => rpc !== null && freshSummary(rpc) === null);
  const [error, setError] = useState<string | null>(null);
  const seq = useRef(0);

  const load = useCallback(
    (force: boolean) => {
      if (!rpc) return;
      const hit = freshSummary(rpc);
      if (!force && hit) {
        setValue(hit);
        return;
      }
      const id = ++seq.current;
      setPending(true);
      getMasterSummary(rpc).then(
        (next) => {
          if (id !== seq.current) return;
          summaryCache = { rpc, value: next, at: Date.now() };
          setValue(next);
          setError(null);
          setPending(false);
        },
        (err: unknown) => {
          if (id !== seq.current) return;
          setError(err instanceof Error ? err.message : String(err));
          setPending(false);
        },
      );
    },
    [rpc],
  );

  useEffect(() => {
    load(false);
  }, [load]);

  let body: ReactNode;
  if (!rpc) body = <p className="home-empty">Connecting to the orchestrator…</p>;
  else if (value) body = <div className="home-summary-body"><Markdown text={value.summary} /></div>;
  else if (pending) body = <p className="home-empty">The orchestrator is writing this week's summary…</p>;
  else body = <p className="home-empty">The summary is unavailable. {error}</p>;

  return (
    <section className="home-card home-summary" aria-live="polite">
      <h3 className="home-block-title">This business week</h3>
      {body}
      <div className="home-summary-foot">
        {value && (
          <span>
            {pending ? "Updating…" : `As of ${clockOf(value.generatedAt)}`} · {value.threads}{" "}
            thread{value.threads === 1 ? "" : "s"}
          </span>
        )}
        {value && error && <span className="home-summary-error">Refresh failed: {error}</span>}
        <button type="button" className="home-summary-refresh" onClick={() => load(true)} disabled={!rpc || pending}>
          Refresh
        </button>
      </div>
    </section>
  );
}

/**
 * HomePage is the landing screen: what needs you, what is running, where to
 * pick up, and a few numbers about the environment. Everything is derived from
 * the thread list App already polls, so it costs no extra requests.
 */
export const HomePage = memo(function HomePage({
  rpc,
  threads,
  projects,
  worktreesToPrune,
  onOpenThread,
  onNewThread,
  onAddProject,
  onShowThreads,
  onShowWorktrees,
}: {
  rpc: Rpc | null;
  threads: ThreadSummary[];
  projects: Project[];
  /** Merged worktrees the Worktrees page can prune. */
  worktreesToPrune: number;
  onOpenThread: (t: ThreadSummary) => void;
  onNewThread: (projectId: string) => void;
  onAddProject: () => void;
  onShowThreads: () => void;
  onShowWorktrees: () => void;
}) {
  const [picked, setPicked] = useState<string | null>(null);
  const names = useMemo(
    () => new Map<string, string>([[GENERAL_ID, GENERAL_PROJECT.name], ...projects.map((p): [string, string] => [p.id, p.name])]),
    [projects],
  );
  // Recomputed with the thread list; the clock only matters at day scale.
  const insight = useMemo(() => homeInsights(threads, Date.now()), [threads]);
  const newIn = picked && names.has(picked) ? picked : defaultNewThreadProject(projects);

  if (projects.length === 0 && threads.length === 0) {
    return (
      <div className="first-run">
        <HomeArt />
        <h2>Welcome to AgentTunnel</h2>
        <p>
          Point it at a folder and direct a team of coding agents. Each thread gets its own worktree
          in a git repository, and everything stays on this machine.
        </p>
        <button type="button" className="primary first-run-cta" onClick={onAddProject}>
          Open a folder…
        </button>
      </div>
    );
  }

  const busiest = insight.busiest;
  const tips: { text: string; action?: { label: string; run: () => void } }[] = [];
  if (insight.stale > 0) {
    tips.push({
      text: `${insight.stale} running thread${insight.stale === 1 ? " has" : "s have"} gone quiet. They may be stuck.`,
      action: { label: "Review", run: onShowThreads },
    });
  }
  if (worktreesToPrune > 0) {
    tips.push({
      text: `${worktreesToPrune} worktree${worktreesToPrune === 1 ? " is" : "s are"} merged and ready to prune.`,
      action: { label: "Prune", run: onShowWorktrees },
    });
  }
  if (insight.dormant > 0) {
    tips.push({
      text: `${insight.dormant} thread${insight.dormant === 1 ? " has" : "s have"} sat untouched for 30 days. Archive what is finished.`,
      action: { label: "Browse", run: onShowThreads },
    });
  }
  tips.push({ text: `${MOD}K jumps to any thread, file or command.` });

  return (
    <div className="home-page">
      <HomeArt />
      <HomeSummary rpc={rpc} />
      {/* Keyed on the count so each change replays a short tick. */}
      <div className="home-tiles">
        {[
          { n: insight.needsYou.length, label: "Need you", tone: "ask" },
          { n: insight.running.length, label: "Running", tone: insight.running.length > 0 ? "run live" : "run" },
          { n: insight.unseen.length, label: "Finished, unseen", tone: "" },
          { n: insight.activeThisWeek, label: "Active this week", tone: "" },
        ].map((s) => (
          <button type="button" key={s.label} className={`home-tile ${s.tone}`} onClick={onShowThreads}>
            <span key={s.n} className="home-tile-n">{s.n}</span>
            <span className="home-tile-label">{s.label}</span>
          </button>
        ))}
      </div>

      <form
        className="home-bar"
        onSubmit={(e) => {
          e.preventDefault();
          if (newIn) onNewThread(newIn);
        }}
      >
        <label className="super-new-label">
          New thread in
          <select
            aria-label="Project for the new thread"
            value={newIn ?? ""}
            disabled={projects.length === 0}
            onChange={(e) => setPicked(e.target.value)}
          >
            {projects.map((p) => (
              <option key={p.id} value={p.id}>{p.name}</option>
            ))}
          </select>
        </label>
        <button type="submit" className="primary" disabled={!newIn}>New thread</button>
        <button type="button" onClick={onAddProject}>Add project</button>
      </form>

      <div className="home-grid">
        <Block title="Running now" rows={insight.running.slice(0, 6)} names={names} onOpen={onOpenThread} empty="Nothing is running." />
        {insight.needsYou.length > 0 && (
          <Block title="Needs you" rows={insight.needsYou.slice(0, 6)} names={names} onOpen={onOpenThread} empty="" />
        )}
        {insight.unseen.length > 0 && (
          <Block title="Finished while you were away" rows={insight.unseen.slice(0, 6)} names={names} onOpen={onOpenThread} empty="" />
        )}
        <Block
          title="Pick up where you left off"
          rows={insight.recent}
          names={names}
          onOpen={onOpenThread}
          empty="No finished threads yet."
        />
        <section className="home-card home-card-insights">
          <h3 className="home-block-title">Insights</h3>
          {busiest && (
            <p className="home-tip">
              {names.get(busiest.place) ?? busiest.place} is your busiest place this week, with {busiest.threads}{" "}
              thread{busiest.threads === 1 ? "" : "s"} touched.
            </p>
          )}
          {tips.map((tip) => (
            <p className="home-tip" key={tip.text}>
              {tip.text}
              {tip.action && (
                <button type="button" className="home-tip-action" onClick={tip.action.run}>
                  {tip.action.label}
                </button>
              )}
            </p>
          ))}
        </section>
      </div>
    </div>
  );
});
