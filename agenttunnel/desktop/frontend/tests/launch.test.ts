// The launcher's start model: modes, the runtime each pins, and the ordered
// calls a launch sends to pin it. Pure data, so this drives it without React.
// Run with: npm test (bun test tests, no extra dependencies).
import { expect, test } from "bun:test";
import {
  INTERVIEW_OPENER,
  LAUNCH_MODES,
  MAX_PLANNERS,
  configProblem,
  defaultConfig,
  initialConfig,
  launchCalls,
  modeRuntimes,
  nextLastLaunch,
  parseLastLaunch,
  withMode,
} from "../src/lib/launch";
import { parseStartArg } from "../src/lib/overlay";

const HARNESSES = ["claude", "codex"];

test("each mode names the runtime it runs on", () => {
  const cfg = {
    ...defaultConfig("implement", "claude"),
    solo: { harness: "claude", model: "opus" },
    leads: [{ harness: "codex" }, { harness: "claude" }],
    plan: [{ harness: "codex" }, { harness: "claude" }],
    design: { harness: "codex" },
  };
  expect(modeRuntimes({ ...cfg, mode: "implement", team: "team" })).toEqual(cfg.leads);
  expect(modeRuntimes({ ...cfg, mode: "implement", team: "solo" })).toEqual([cfg.solo]);
  expect(modeRuntimes({ ...cfg, mode: "plan" })).toEqual(cfg.plan);
  expect(modeRuntimes({ ...cfg, mode: "design" })).toEqual([cfg.design]);
  expect(modeRuntimes({ ...cfg, mode: "review" })).toEqual([cfg.solo]);
});

test("a fresh config pins the first harness everywhere and no model", () => {
  const cfg = defaultConfig("implement", "claude");
  expect(cfg.mode).toBe("implement");
  expect(cfg.team).toBe("team");
  expect(cfg.solo).toEqual({ harness: "claude" });
  expect(cfg.leads).toEqual([{ harness: "claude" }]);
  expect(cfg.plan).toEqual([{ harness: "claude" }]);
  expect(cfg.design).toEqual({ harness: "claude" });
  expect(cfg.designers).toBe(1);
});

test("switching modes carries the harness already pinned, keeping models", () => {
  const cfg = {
    ...defaultConfig("implement", "claude"),
    solo: { harness: "claude", model: "opus", variant: "high" },
  };
  const design = withMode(cfg, "design", "claude");
  expect(design.mode).toBe("design");
  expect(design.design).toEqual({ harness: "claude" });
  // The pickers that stay dormant keep their values for a switch back.
  expect(design.solo).toEqual(cfg.solo);
  expect(withMode(design, "design", "codex")).toBe(design);
});

test("a team implement pins the lead overrides, and only the ones that override", () => {
  const cfg = {
    ...defaultConfig("implement", "claude"),
    leads: [{ harness: "" }, { harness: "codex", model: "gpt", variant: "high" }],
  };
  // The team widens before lead 2 is addressed: a fresh thread has one slot, and
  // the decider rejects an index past it. Lead 1 inherits the Orchestrator role,
  // so its empty override is left out rather than pinning nothing.
  expect(launchCalls("t1", cfg)).toEqual([
    { method: "thread.setLeads", params: { threadId: "t1", count: 2 } },
    {
      method: "thread.setLeadRuntime",
      params: { threadId: "t1", index: 1, harness: "codex", model: "gpt", variant: "high" },
    },
  ]);
});

test("a single-lead team sends no lead count", () => {
  expect(launchCalls("t1", defaultConfig("implement", "claude"))).toEqual([
    {
      method: "thread.setLeadRuntime",
      params: { threadId: "t1", index: 0, harness: "claude", model: "", variant: "" },
    },
  ]);
});

test("solo implement pins the solo runtime", () => {
  const cfg = { ...defaultConfig("implement", "claude", "solo"), solo: { harness: "claude", model: "opus" } };
  expect(launchCalls("t1", cfg)).toEqual([
    { method: "thread.setSolo", params: { threadId: "t1", harness: "claude", model: "opus", variant: "" } },
  ]);
});

test("plan pins the whole panel, one call", () => {
  const cfg = {
    ...defaultConfig("plan", "claude"),
    plan: [{ harness: "codex", model: "gpt" }, { harness: "claude" }],
  };
  expect(launchCalls("t1", cfg)).toEqual([
    {
      method: "thread.setPlan",
      params: {
        threadId: "t1",
        runtimes: [
          { harness: "codex", model: "gpt", variant: "" },
          { harness: "claude", model: "", variant: "" },
        ],
      },
    },
  ]);
});

test("design pins the designer and the designer count", () => {
  const cfg = { ...defaultConfig("design", "codex"), design: { harness: "codex", model: "gpt" } };
  expect(launchCalls("t1", cfg)).toEqual([
    {
      method: "thread.setDesign",
      params: { threadId: "t1", harness: "codex", model: "gpt", variant: "", designers: 1 },
    },
  ]);
});

test("a multi-designer launch sends the count with the picked runtime", () => {
  const cfg = {
    ...defaultConfig("design", "claude"),
    design: { harness: "claude", model: "opus" },
    designers: 3,
  };
  expect(launchCalls("t1", cfg)).toEqual([
    {
      method: "thread.setDesign",
      params: { threadId: "t1", harness: "claude", model: "opus", variant: "", designers: 3 },
    },
  ]);
  expect(configProblem(cfg, HARNESSES)).toBeNull();
});

test("review turns solo on before the interview, because the interview needs solo", () => {
  // The decider rejects an interview on a thread without solo mode, so the order
  // is part of the contract, not an accident.
  const cfg = { ...defaultConfig("review", "claude"), solo: { harness: "claude", model: "opus" } };
  const calls = launchCalls("t1", cfg);
  expect(calls.map((c) => c.method)).toEqual(["thread.setSolo", "thread.setInterview"]);
  expect(calls[1].params).toEqual({ threadId: "t1", enabled: true });
});

test("a launch pins exactly one mode, whatever it was before", () => {
  // The panel keeps every picker's value so switching back restores it; only the
  // running mode may reach the daemon.
  const soloPinned = { ...defaultConfig("implement", "claude"), solo: { harness: "claude", model: "opus" } };
  expect(launchCalls("t1", { ...soloPinned, mode: "plan" }).map((c) => c.method)).toEqual(["thread.setPlan"]);
  expect(launchCalls("t1", { ...soloPinned, mode: "design" }).map((c) => c.method)).toEqual(["thread.setDesign"]);
  expect(launchCalls("t1", { ...soloPinned, mode: "review" }).map((c) => c.method)).toEqual([
    "thread.setSolo",
    "thread.setInterview",
  ]);
});

test("the interview opener is the one App already sends", () => {
  // Hoisted so the launcher's review Start and the app's interview agree.
  expect(INTERVIEW_OPENER).toBe("Take in this PR, then walk me through it.");
});

test("/start reads a mode off its first word and leaves the old form working", () => {
  expect(parseStartArg("")).toEqual({ mode: "implement", prompt: "" });
  expect(parseStartArg("fix the build")).toEqual({ mode: "implement", prompt: "fix the build" });
  expect(parseStartArg("plan")).toEqual({ mode: "plan", prompt: "" });
  expect(parseStartArg("review https://github.com/o/r/pull/9")).toEqual({
    mode: "review",
    prompt: "https://github.com/o/r/pull/9",
  });
  // Surrounding and repeated whitespace collapses: this is a command line, not
  // a prompt that should keep its indentation.
  expect(parseStartArg("  design  the  pipeline ")).toEqual({ mode: "design", prompt: "the pipeline" });
  // A mode name only counts as the first whole word.
  expect(parseStartArg("planning mode")).toEqual({ mode: "implement", prompt: "planning mode" });
});

test("a config with no harness is refused before Start rather than by the daemon", () => {
  expect(configProblem({ ...defaultConfig("design", ""), design: {} }, HARNESSES)).toBe("Pick a harness first.");
  expect(configProblem(defaultConfig("implement", "claude"), HARNESSES)).toBeNull();
});

test("an unknown or disabled harness is refused", () => {
  expect(configProblem(defaultConfig("design", "nope"), HARNESSES)).toBe("Unknown harness “nope”.");
  // A disabled harness is not in the enabled list, so a config pinning it fails.
  expect(configProblem(defaultConfig("plan", "codex"), ["claude"])).toBe("Unknown harness “codex”.");
});

test("a designer count outside 1..4 is refused in design mode", () => {
  expect(configProblem({ ...defaultConfig("design", "claude"), designers: 0 }, HARNESSES)).toBe(
    "Designers must be between 1 and 4.",
  );
  expect(configProblem({ ...defaultConfig("design", "claude"), designers: 5 }, HARNESSES)).toBe(
    "Designers must be between 1 and 4.",
  );
  // The count only means something in design mode, so other modes never refuse.
  expect(configProblem({ ...defaultConfig("implement", "claude"), designers: 0 }, HARNESSES)).toBeNull();
});

test("a plan with no planners is refused", () => {
  expect(configProblem({ ...defaultConfig("plan", "claude"), plan: [] }, HARNESSES)).toBe(
    "Pick at least one planner.",
  );
});

test("a team whose leads all inherit the Orchestrator role still launches", () => {
  // An empty lead harness pins nothing and inherits, so it is not a "pick a
  // harness" problem; only a pinned harness that does not exist is.
  const cfg = { ...defaultConfig("implement", ""), leads: [{}, {}] };
  expect(configProblem(cfg, HARNESSES)).toBeNull();
  expect(launchCalls("t1", cfg)).toEqual([{ method: "thread.setLeads", params: { threadId: "t1", count: 2 } }]);
});

test("every thread-wide mode needs a harness; a team may inherit all of them", () => {
  // A team of leads with no overrides runs the roles' harnesses, which is a
  // valid launch. Every other mode pins its runtime on the thread itself.
  expect(configProblem(defaultConfig("implement", ""), HARNESSES)).toBeNull();
  for (const { mode } of LAUNCH_MODES.filter((m) => m.mode !== "implement")) {
    expect(configProblem(defaultConfig(mode, ""), HARNESSES)).toBe("Pick a harness first.");
  }
  const solo = { ...defaultConfig("implement", ""), team: "solo" as const };
  expect(configProblem(solo, HARNESSES)).toBe("Pick a harness first.");
});

test("the saved launch survives a missing or malformed value", () => {
  expect(parseLastLaunch(null)).toEqual({});
  expect(parseLastLaunch("not json")).toEqual({});
  expect(parseLastLaunch('"a string"')).toEqual({});
  expect(parseLastLaunch('{"mode":"plan","team":"solo"}')).toEqual({ mode: "plan", team: "solo" });
});

test("a fresh start opens on the last mode, team and runtime", () => {
  const last = {
    mode: "plan" as const,
    team: "solo" as const,
    runtimes: { plan: [{ harness: "codex", model: "gpt" }] },
  };
  const cfg = initialConfig(last, "claude");
  expect(cfg.mode).toBe("plan");
  expect(cfg.plan).toEqual([{ harness: "codex", model: "gpt" }]);
  // Modes the saved value does not cover still get their fallback harness.
  expect(cfg.solo).toEqual({ harness: "claude" });
});

test("an unknown saved mode falls back to implement", () => {
  const cfg = initialConfig({ mode: "nope" as never }, "claude");
  expect(cfg.mode).toBe("implement");
  expect(cfg.team).toBe("team");
});

test("saved solo and team runtimes go to the right slot", () => {
  const solo = initialConfig({ mode: "implement", team: "solo", runtimes: { implement: [{ harness: "codex" }] } }, "claude");
  expect(solo.solo).toEqual({ harness: "codex" });
  expect(solo.team).toBe("solo");
  const team = initialConfig({ mode: "implement", team: "team", runtimes: { implement: [{ harness: "a" }, { harness: "b" }] } }, "claude");
  expect(team.leads).toEqual([{ harness: "a" }, { harness: "b" }]);
});

test("a saved plan panel is capped at the planner budget", () => {
  const many = Array.from({ length: MAX_PLANNERS + 2 }, () => ({ harness: "claude" }));
  const cfg = initialConfig({ mode: "plan", runtimes: { plan: many } }, "claude");
  expect(cfg.plan).toHaveLength(MAX_PLANNERS);
});

test("the next launch remembers each mode's runtime and the latest choice", () => {
  const prev = { mode: "plan" as const, team: "team" as const, runtimes: { review: [{ harness: "codex" }] } };
  const cfg = { ...defaultConfig("design", "claude"), design: { harness: "claude", model: "opus" } };
  const next = nextLastLaunch(prev, cfg);
  expect(next.mode).toBe("design");
  expect(next.team).toBe("team");
  expect(next.runtimes?.design).toEqual([{ harness: "claude", model: "opus" }]);
  expect(next.designers).toBe(1);
  // Other modes' remembered runtimes survive the merge.
  expect(next.runtimes?.review).toEqual([{ harness: "codex" }]);
});

test("a saved designer count is remembered and capped", () => {
  const cfg = initialConfig(
    { mode: "design", designers: 3, runtimes: { design: [{ harness: "codex" }] } },
    "claude",
  );
  expect(cfg.designers).toBe(3);
  const capped = initialConfig(
    { mode: "design", designers: 9, runtimes: { design: [{ harness: "codex" }] } },
    "claude",
  );
  expect(capped.designers).toBe(4);
});

test("a non-design launch keeps the saved designer count", () => {
  const design = { ...defaultConfig("design", "claude"), designers: 3 };
  const afterDesign = nextLastLaunch({}, design);
  expect(afterDesign.designers).toBe(3);
  const solo = { ...defaultConfig("implement", "claude", "solo"), designers: 1 };
  expect(nextLastLaunch(afterDesign, solo).designers).toBe(3);
});

test("a saved designer count is restored whatever the saved mode", () => {
  const cfg = initialConfig(
    { mode: "implement", team: "solo", designers: 3, runtimes: { implement: [{ harness: "codex" }] } },
    "claude",
  );
  expect(cfg.mode).toBe("implement");
  expect(cfg.designers).toBe(3);
});
