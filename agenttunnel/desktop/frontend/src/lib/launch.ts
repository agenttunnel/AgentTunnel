/**
 * Launching a thread's first turn from the launcher: the mode (implement,
 * plan, design, review), the runtime that mode runs on, and the ordered RPC
 * calls that pin all of it before the first message. Pure data, no React: the
 * launcher's start panel renders it and its tests drive it directly.
 *
 * A thread's configuration is a set of independent RPCs the app's setup view
 * sends one at a time (`thread.setSolo`, `thread.setPlan`, `thread.setDesign`,
 * `thread.setInterview`). Launching applies them up front so the first turn
 * already runs the picked runtime instead of the roles' defaults.
 */

import type { LeadRuntimeView } from "./appTypes";

export type LaunchMode = "implement" | "plan" | "design" | "review";

/** How an implement thread runs: an orchestrator team or one agent. Absent in
 * every other mode, which runs without a team by construction. */
export type LaunchTeam = "team" | "solo";

export type LaunchConfig = {
  mode: LaunchMode;
  team: LaunchTeam;
  /** The implement mode's agent pickers: the solo agent, or one per lead. */
  solo: LeadRuntimeView;
  leads: LeadRuntimeView[];
  /** The plan panel, one runtime per planner. One planner is a solo plan. */
  plan: LeadRuntimeView[];
  design: LeadRuntimeView;
  /** How many designers AutoPilot elects per turn in design mode; 1 is the picked designer alone. */
  designers: number;
};

/** The most planners a plan panel holds; mirrors contracts.MaxPlanners. */
export const MAX_PLANNERS = 4;

/** The most designers AutoPilot elects; mirrors contracts.MaxDesigners. */
export const MAX_DESIGNERS = 4;

/** The first message of a PR interview: the daemon reads the branch, and the
 * agent ingests it and writes the summary and diagrams. A review launched with
 * no prompt of its own sends this so the agent starts by reading the PR. */
export const INTERVIEW_OPENER = "Take in this PR, then walk me through it.";

/** What a plan panel explains under its planners; the setup view and the
 * launcher both render it, so it lives here rather than in either. */
export function planHint(count: number): string {
  return count > 1
    ? "Each planner drafts on its own, from its own angle; planner 1 merges the drafts and records where they differed."
    : "One planner drafts the plan. Add a planner on another model to get independent drafts merged into one.";
}

/** What a lead panel explains: a lead without an override inherits the role. */
export const LEADS_HINT = "Each lead runs the Orchestrator's runtime unless you override it here.";

/** What the designer count explains; the setup view, the wizard and the
 * launcher all render it. */
export function designHint(count: number): string {
  return count > 1
    ? "AutoPilot elects this many designers; they propose, discuss, and converge on one design."
    : "One designer draws the design. Raise the count and AutoPilot elects a panel that proposes, discusses, and converges on one design.";
}

/** The modes as rows: label, one-line explanation, and whether it needs a
 * harness to start. Review needs one too: its agent answers as the PR. */
export const LAUNCH_MODES: { mode: LaunchMode; label: string; sub: string }[] = [
  { mode: "implement", label: "Implement", sub: "An orchestrator plans the work and dispatches a team." },
  { mode: "plan", label: "Plan", sub: "Planners read the repo and draft a plan. Nothing is changed." },
  { mode: "design", label: "Design", sub: "Designers draw the system as diagrams you can edit. Nothing is changed." },
  { mode: "review", label: "PR review", sub: "A solo agent reads a pull request and answers as it." },
];

/** The runtime a mode pins: solo for implement-solo and review, the lead runtimes
 * for a team, the planners, or the designer. */
export function modeRuntimes(cfg: LaunchConfig): LeadRuntimeView[] {
  if (cfg.mode === "plan") return cfg.plan;
  if (cfg.mode === "design") return [cfg.design];
  if (cfg.mode === "review") return [cfg.solo];
  return cfg.team === "solo" ? [cfg.solo] : cfg.leads;
}

/** The first harness a mode can pin: the picker's own value, else the current
 * solo one, else the Orchestrator role's, else the first enabled harness.
 * Every fallback is empty-safe: no harness yields "". */
export function firstHarness(current: string, fallbacks: string[] = []): string {
  for (const h of [current, ...fallbacks]) if (h) return h;
  return "";
}

/** A fresh config for a mode: the runtime it needs gets the first harness, and
 * every picker starts at the harness default model and thinking level. */
export function defaultConfig(mode: LaunchMode, harness: string, team: LaunchTeam = "team"): LaunchConfig {
  const rt: LeadRuntimeView = harness ? { harness } : {};
  return {
    mode,
    team,
    solo: rt,
    leads: [rt],
    plan: [rt],
    design: rt,
    designers: 1,
  };
}

/** Switches modes, carrying the harness the current mode already pinned so the
 * pickers do not jump back to a default the user did not choose. */
export function withMode(cfg: LaunchConfig, mode: LaunchMode, harness: string): LaunchConfig {
  if (cfg.mode === mode) return cfg;
  const pin = (rt: LeadRuntimeView): LeadRuntimeView =>
    rt.harness ? rt : harness ? { harness } : {};
  return {
    ...cfg,
    mode,
    solo: pin(cfg.solo),
    leads: cfg.leads.length > 0 ? cfg.leads.map(pin) : [pin({})],
    plan: cfg.plan.length > 0 ? cfg.plan.map(pin) : [pin({})],
    design: pin(cfg.design),
  };
}

/** One RPC: its method and params. The launcher's `launch` sends them in order. */
export type LaunchCall = { method: string; params: Record<string, unknown> };

const flat = (rt: LeadRuntimeView) => ({
  harness: rt.harness ?? "",
  model: rt.model ?? "",
  variant: rt.variant ?? "",
});

/**
 * The calls that pin a thread's config before its first turn, in the order the
 * decider accepts them. The modes are exclusive and the newer choice wins, so a
 * launch only ever sets the one it runs: setting a stale solo runtime first
 * would make a plan launch clear it again, and vice versa. A review is a solo
 * runtime plus the interview, because an interview needs solo mode on.
 *
 * A thread-wide runtime needs a non-empty harness: the decider rejects an
 * invalid one, and an empty one would clear the mode it was meant to set. A
 * lead needs none — an empty override means "inherit the Orchestrator role".
 */
export function launchCalls(threadId: string, cfg: LaunchConfig): LaunchCall[] {
  const calls: LaunchCall[] = [];
  if (cfg.mode === "plan") {
    calls.push({
      method: "thread.setPlan",
      params: { threadId, runtimes: cfg.plan.map(flat) },
    });
  } else if (cfg.mode === "design") {
    calls.push({
      method: "thread.setDesign",
      params: { threadId, ...flat(cfg.design), designers: cfg.designers },
    });
  } else if (cfg.mode === "review") {
    calls.push({ method: "thread.setSolo", params: { threadId, ...flat(cfg.solo) } });
    calls.push({ method: "thread.setInterview", params: { threadId, enabled: true } });
  } else if (cfg.team === "solo") {
    calls.push({ method: "thread.setSolo", params: { threadId, ...flat(cfg.solo) } });
  } else {
    // The team widens first: a fresh thread has one lead slot, and the decider
    // rejects a lead runtime past the team's last index plus one.
    if (cfg.leads.length > 1) {
      calls.push({ method: "thread.setLeads", params: { threadId, count: cfg.leads.length } });
    }
    cfg.leads.forEach((rt, index) => {
      // A lead with no harness inherits the Orchestrator role; sending that
      // empty override would pin nothing, so the team stays as it is.
      if (!rt.harness) return;
      calls.push({ method: "thread.setLeadRuntime", params: { threadId, index, ...flat(rt) } });
    });
  }
  return calls;
}

/** Why a config cannot be launched yet, or null when it can. A thread-wide
 * runtime needs a harness or the decider would reject it; a lead may go
 * without one, inheriting the Orchestrator role, so only a pinned harness is
 * checked there. */
export function configProblem(cfg: LaunchConfig, harnesses: string[]): string | null {
  if (cfg.mode === "plan" && cfg.plan.length === 0) return "Pick at least one planner.";
  if (cfg.mode === "design" && (cfg.designers < 1 || cfg.designers > MAX_DESIGNERS))
    return `Designers must be between 1 and ${MAX_DESIGNERS}.`;
  const inherited = cfg.mode === "implement" && cfg.team === "team";
  if (!inherited && modeRuntimes(cfg).some((rt) => !rt.harness)) return "Pick a harness first.";
  for (const rt of modeRuntimes(cfg)) {
    if (rt.harness && !harnesses.includes(rt.harness)) return `Unknown harness “${rt.harness}”.`;
  }
  return null;
}

/** Saved launches under this key shape the next one: the last mode and team
 * choice, and the last runtime each mode ran on. */
export const LAST_LAUNCH_KEY = "at.lastLaunch";

export type LastLaunch = {
  mode?: LaunchMode;
  team?: LaunchTeam;
  runtimes?: Partial<Record<LaunchMode, LeadRuntimeView[]>>;
  /** How many designers the last design launch ran with. */
  designers?: number;
};

/** Parses the saved launch, tolerating anything a previous version wrote. */
export function parseLastLaunch(raw: string | null): LastLaunch {
  try {
    const v = JSON.parse(raw ?? "null") as LastLaunch | null;
    return v && typeof v === "object" ? v : {};
  } catch {
    return {};
  }
}

/** The config a fresh launch view opens with: the last mode and team, and for
 * the current mode the runtime it last ran on. Falls back to defaults for
 * anything the saved value does not cover. */
export function initialConfig(last: LastLaunch, fallbackHarness: string): LaunchConfig {
  const mode = last.mode && LAUNCH_MODES.some((m) => m.mode === last.mode) ? last.mode : "implement";
  const team = last.team === "solo" ? "solo" : "team";
  const base = defaultConfig(mode, fallbackHarness, team);
  const savedDesigners =
    typeof last.designers === "number" && last.designers >= 1 ? Math.min(last.designers, MAX_DESIGNERS) : 1;
  const saved = last.runtimes?.[mode];
  if (!saved || saved.length === 0) return { ...base, designers: savedDesigners };
  if (mode === "plan") return { ...base, plan: saved.slice(0, MAX_PLANNERS), designers: savedDesigners };
  if (mode === "design") return { ...base, design: saved[0], designers: savedDesigners };
  if (mode === "review") return { ...base, solo: saved[0], designers: savedDesigners };
  if (team === "solo") return { ...base, solo: saved[0], designers: savedDesigners };
  return { ...base, leads: saved, designers: savedDesigners };
}

/** What the next launch remembers: the chosen mode and team, and each mode's
 * last runtime, merged over whatever was saved before. */
export function nextLastLaunch(prev: LastLaunch, cfg: LaunchConfig): LastLaunch {
  const runtimes: Partial<Record<LaunchMode, LeadRuntimeView[]>> = { ...prev.runtimes };
  runtimes[cfg.mode] = modeRuntimes(cfg);
  return {
    mode: cfg.mode,
    team: cfg.team,
    runtimes,
    designers: cfg.mode === "design" ? cfg.designers : prev.designers,
  };
}
