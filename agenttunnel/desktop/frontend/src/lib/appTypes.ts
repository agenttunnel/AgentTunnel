import type { AgentQuestion } from "./questions";
import type { MailboxMessage } from "./graph";
import type { TaskItem } from "./tasks";
import type { ToolCall } from "./toolCalls";
import type { TurnUsage, UsageEntry, UsageStep } from "./usage";
import type { Message } from "../components/Transcript";

export type Role = {
  id: string;
  name: string;
  defaultHarness: string;
  defaultModel: string;
  builtin: boolean;
};
export type Agent = {
  id: string;
  threadId?: string;
  parentAgentId?: string;
  name?: string;
  role: string;
  harness: string;
  model: string;
  /** The harness's own id for the latest run; set once the harness reports it. */
  harnessSession?: string;
  task: string;
  /** Babysitter pairing: on a babysitter this names the executor it watches; on that
   * executor it names the babysitter. Absent when unpaired. */
  babysit?: string;
  dependsOn?: string[];
  status: string;
  reason?: string;
  pipelineId?: string;
  startedAt?: string;
  endedAt?: string;
};
export type LogEntry = { agentId: string; kind: string; text: string; at: string; tool?: ToolCall };
/** submitted comments were already handed to the team in a review turn. */
export type ReviewComment = {
  id: string;
  file: string;
  line: number;
  endLine: number;
  side?: "old" | "new";
  body: string;
  submitted: boolean;
};
/** A reviewer's inline thread on a diff line; replies run oldest first. */
export type ReviewThread = {
  id: string;
  file: string;
  line: number;
  endLine: number;
  side?: "old" | "new";
  body: string;
  authorId: string;
  status: "open" | "resolved";
  replies?: { authorId: string; body: string; at: string }[] | null;
  openedAt: string;
  updatedAt: string;
};
/** One lead's runtime override. Empty fields inherit the Orchestrator role's runtime. */
export type LeadRuntimeView = { harness?: string; model?: string; variant?: string };

export type ThreadState = {
  id: string;
  title: string;
  autoMode: boolean;
  /** The thread's own auto-mode allowlist; empty inherits the environment's. */
  autoApprovedModels?: Record<string, string[]> | null;
  /** The models Autopilot may pick for this thread; absent inherits Settings' list. */
  autopilotModels?: AutopilotModelView[] | null;
  peerMailbox: boolean;
  /** Opted out of Autopilot; absent means it follows the environment's setting. */
  autopilotOff?: boolean;
  /** Ralph loop: a solo turn re-runs until its reply reports done. */
  ralph?: boolean;
  /** Seconds between workflow status reports while a turn runs; 0 is off. */
  statusPeriodSeconds?: number;
  /** Orchestrator team size; zero or absent means one lead. */
  leads?: number;
  /** Per-lead runtime overrides by lead index; an empty harness inherits the Orchestrator role. */
  leadRuntimes?: LeadRuntimeView[];
  /** Solo override: one agent on one harness, no orchestrator team. Absent means orchestrator mode. */
  soloRuntime?: LeadRuntimeView;
  /** Plan panel: planners that draft a plan and change nothing. One is a solo plan, several a multi-model plan. Absent means not a plan thread. */
  planRuntimes?: LeadRuntimeView[];
  /** Design mode: one designer that draws mermaid diagrams and changes nothing. Absent means not a design thread. */
  designRuntime?: LeadRuntimeView;
  /** How many designers AutoPilot elects per turn; 0 or absent is one. Absent means not a design thread. */
  designers?: number;
  /** A PR interview: the solo agent reads the branch against main and answers as the PR. */
  interview?: boolean;
  /** The pull or merge request a review opened on; absent for the project's own branch. */
  reviewUrl?: string;
  /** The fixes a review handed off, oldest first: which findings went to which thread. */
  reviewFixes?: ReviewFixLink[] | null;
  /** The workflow run this thread shows; the run itself is read via workflow.runGet. */
  workflowRun?: string;
  /** The thread showing the workflow run that opened this stage. */
  workflowFrom?: string;
  /** Findings posted as comments on the request, by finding key. */
  reviewPublished?: { key: string; url: string }[] | null;
  /** The first review of a multi-request batch; absent for a single review. */
  reviewBatch?: string;
  /** The other PRs this review covers, beside reviewUrl (the first); each has its own worktree. */
  checkouts?: ReviewCheckout[] | null;
  /** Reviewers that read the change in parallel before the solo reviewer merges them; 0, 1 or absent is one. */
  reviewAgents?: number;
  /** The previous pipeline stage: the plan a build implements, the build a review reads. */
  pipelineFrom?: string;
  messages: Message[] | null;
  mailbox: MailboxMessage[] | null;
  agents: Record<string, Agent> | null;
  agentOrder: string[] | null;
  usage: Record<string, UsageEntry> | null;
  steps: Record<string, UsageStep[]> | null;
  turn: number;
  turns: TurnUsage[] | null;
  shared: Record<string, string> | null;
  /** Who last wrote each shared key; empty means the orchestrator. Absent on older daemons. */
  sharedAuthors?: Record<string, string> | null;
  sharedOrder?: string[] | null;
  reviewComments: ReviewComment[] | null;
  /** Reviewer threads on diff lines. Absent on daemons that predate them. */
  reviewThreads?: ReviewThread[] | null;
  /** Who started this thread; absent on daemons that predate it means user. */
  owner?: "user" | "orchestrator";
  /** A General thread: no project, no worktree. Absent means it has a project. */
  general?: boolean;
  /** Agent questions for the human, oldest first. Pending ones await an answer. */
  questions?: AgentQuestion[] | null;
  /** The agreed task list, in the order the leads added it. */
  tasks?: TaskItem[] | null;
};
/** Where a review hands a fix: a subthread on its checkout, a thread of its own, or back to the build. */
export type ReviewFixKind = "subthread" | "thread" | "build";
/** A PR a review covers beside its first one, with the worktree its head is fetched into. */
export type ReviewCheckout = {
  url: string;
  title?: string;
  worktree: { path: string; branch: string; base: string };
};
/** A finding a fix covers. `pr` is the PR number it is about, absent for the first request. */
export type ReviewFindingRef = { key: string; title: string; pr?: number };
/** One fix a review handed off, recorded by the daemon on the review thread. */
export type ReviewFixLink = { threadId: string; kind: ReviewFixKind; findings: ReviewFindingRef[] };

export type ThreadSummary = {
  id: string;
  title: string;
  projectId?: string;
  /** The group label; threads with the same label are one group. Absent means ungrouped. */
  group?: string;
  /** A General thread: no project, no worktree. Absent means it has a project. */
  general?: boolean;
  /** The first human message, truncated by the daemon for list search. */
  firstPrompt?: string;
  /** Set on a subthread: the thread that started it. */
  parentThreadId?: string;
  /** The previous pipeline stage: the plan a build implements, the build a review reads. */
  pipelineFrom?: string;
  /** This thread's pipeline stage, derived from its mode. Absent on older daemons. */
  mode?: "design" | "plan" | "implement" | "review";
  /** Who started this thread; absent (older threads) means user. */
  owner?: "user" | "orchestrator";
  updatedAt?: string;
  messages: number;
  agents: number;
  /** The only agent's harness on a solo thread; drives the row's tint. */
  harness?: string;
  autoMode: boolean;
  /** Filed by the user; shown in the board's Archived column. */
  archived?: boolean;
  runningAgents?: number;
  staleAfterSeconds?: number;
  stale?: boolean;
  /** When the user last opened the thread; absent means never. */
  lastSeenAt?: string;
  /** A finished turn ended after the last view (derived by the daemon). */
  unseen?: boolean;
  /** Agent questions still waiting on the human. */
  pendingQuestions?: number;
  /** Everything waiting on the human: questions, unread review verdicts and
   * — when the caller opted in to the approvals leg — PR review decisions. */
  decisions?: number;
  /** The thread's own worktree; its branch is what a PR is opened from. */
  worktree?: { path: string; branch: string; base: string } | null;
  /** The pull or merge request a review opened on. */
  reviewUrl?: string;
  /** A draft has not had its first turn yet. */
  draft?: boolean;
  /** The GitLab issue the thread was started from, if any. */
  issue?: { provider: string; iid: number; title: string; url: string } | null;
  /** Solo override: one agent on one harness, no orchestrator team. Absent means orchestrator mode. */
  soloRuntime?: LeadRuntimeView;
  /** Plan panel; absent means not a plan thread. */
  planRuntimes?: LeadRuntimeView[];
  /** Design mode runtime; absent means not a design thread. */
  designRuntime?: LeadRuntimeView;
  /** How many designers AutoPilot elects per turn; 0 or absent is one. Absent means not a design thread. */
  designers?: number;
  /** Set while the thread is scheduled: it starts once these threads finish. */
  waiting?: { dependsOn: string[]; prompt: string };
  /** Thread ids whose completion has triggered relaunches of this one. */
  triggeredFrom?: string[];
  /** The thread that relaunched this one, when another thread controls it. */
  controlledBy?: string;
  /** The workflow run this thread shows — the one its composer started, or
   * the one it was opened for. The run itself is read via workflow.runGet. */
  workflowRun?: string;
  /** The reviews that handed this thread findings to fix, with those findings. */
  fixOf?: { reviewId: string; findings: ReviewFindingRef[] }[];
};

export type Project = { id: string; name: string; path: string; threads: number };

/** The top-level pages shown when no project is open. */
export type HomePage =
  | "home"
  | "projects"
  | "threads"
  | "inherited"
  | "orchestrator"
  | "worktrees"
  | "clusters"
  | "pulls"
  | "deliverables"
  | "stats"
  | "knowledge"
  | "workflows";
export const HOME_LABEL: Record<HomePage, string> = {
  home: "Home",
  projects: "Projects",
  threads: "All threads",
  inherited: "Inherited context",
  orchestrator: "Orchestrator",
  worktrees: "Worktrees",
  clusters: "Clusters",
  pulls: "Pull requests",
  deliverables: "Deliverables",
  stats: "Stats",
  knowledge: "Knowledge",
  workflows: "Workflows",
};

export type DiffLine = { old?: number; new?: number; kind: string; text: string };
export type DiffFile = {
  path: string;
  oldPath?: string;
  additions: number;
  deletions: number;
  lines: DiffLine[] | null;
};
export type Diff = { files: DiffFile[] | null; raw: string; empty: boolean };
export type HarnessInfo = {
  all: string[];
  available: string[];
  enabled: string[] | null;
  models: Record<string, string[]> | null;
};
export type RoleConfigView = {
  id: string;
  name: string;
  harness: string;
  model: string;
  variant: string;
  builtin: boolean;
  enabled: boolean;
  required: boolean;
  experimental: boolean;
};
export type AutopilotModelView = { harness: string; model?: string; note?: string; disabled?: boolean };
export type AutopilotDecisionModelView = {
  spec: string;
  model: string;
  label: string;
  size: string;
  note: string;
};
export type AutopilotRuntime = "local" | "docker" | "podman";
export type AutopilotServeStatus = {
  state: "stopped" | "starting" | "running" | "failed";
  runtime?: AutopilotRuntime;
  error?: string;
};
/** The experimental Autopilot's setup. */
export type AutopilotView = {
  mode: "off" | "shadow" | "on";
  /** The daemon runs the decision model itself, as a llama-server child or a Docker/Podman container. */
  serve: boolean;
  /** How the served model runs. Absent on a daemon that predates container serving. */
  runtime?: AutopilotRuntime;
  /** Hugging Face spec of the model the daemon serves. Absent on a daemon that predates model choices. */
  serveModel?: string;
  endpoint: string;
  decisionModel: string;
  rules: string;
  models: AutopilotModelView[];
};
export type SettingsView = {
  /** Absent on a daemon that predates Autopilot. */
  autopilot?: AutopilotView;
  /** Where the daemon-run decision model is. Absent on a daemon that predates serving. */
  autopilotServe?: AutopilotServeStatus;
  /** Decision models the daemon can serve. Absent on a daemon that predates model choices. */
  autopilotDecisionModels?: AutopilotDecisionModelView[];
  workdir: string;
  autoMode: boolean;
  /** Every harness key, each with its sorted approved model list. Saved per harness. */
  approvedByHarness?: Record<string, string[]>;
  /** Union across harnesses, kept for older readers. Do not send it back. */
  approvedModels: string[] | null;
  experimentalRoles: boolean;
  /** Experimental: agents may answer with ```fluid HTML pages rendered in the thread. */
  fluidUI?: boolean;
  /** Experimental: the workflow builder shows, and workflows can be saved and run. */
  workflows?: boolean;
  roles: RoleConfigView[];
  /** Master orchestrator override; empty fields inherit the Orchestrator role. */
  lead?: LeadRuntimeView;
  configPath: string;
  staleAfterMinutes?: number;
  /** The user's standing rules for review mode, sent to every reviewer pass. */
  reviewRules?: string;
};
export type DependencyStatus = "ok" | "outdated" | "missing";
export type DependencyView = {
  name: string;
  installed: boolean;
  version?: string;
  minVersion: string;
  status: DependencyStatus;
};

/** What the project screen shows: its threads as a card list or a status
 * board, or its repository's pull requests. */
export type ThreadView = "list" | "board" | "prs";
/** The center pane's tab. "panel" shows the aside panel picked in the tab strip. */
export type MainTab = "chat" | "design" | "review" | "files" | "context" | "graph" | "board" | "doc" | "p2p" | "panel";

// Release notes for the build that an update just installed. The daemon hands
// them out once, on the first start of that version.
export interface ReleaseNotes {
  version: string;
  body: string;
}
