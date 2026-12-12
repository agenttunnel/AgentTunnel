/** How often the board re-reads PR state while it is open. */
export const THREAD_PR_POLL_MS = 20_000;
/** The Worktrees page leans on PR state for its merged highlights, so it checks
 * sooner and more often than the board. pr.states is a cache peek; the forge
 * refresh keeps its own TTL, so polling does not add CLI calls. */
export const WORKTREE_PR_POLL_MS = 10_000;
export const WORKTREE_PR_WARM_MS = 3_000;
/** Worktree lists run git in every checkout, so the global page loads a few
 * projects at a time instead of forking every project's git at once. */
export const WORKTREE_PROJECT_BATCH = 3;
/** The daily prune scan runs in the background, once per day per client. It
 * looks at every project's checkouts, waits for pr.states to answer (the first
 * peek starts the forge fetch), then asks before removing anything. */
export const WORKTREE_SCAN_MS = 24 * 60 * 60_000;
export const WORKTREE_SCAN_CHECK_MS = 15 * 60_000;
export const WORKTREE_SCAN_RETRY_MS = 4_000;
export const WORKTREE_SCAN_TIMEOUT_MS = 90_000;
export const WORKTREE_SCAN_START_DELAY_MS = 2_500;
export const WORKTREE_SCAN_KEY = "at.worktreeScan";
/** The newest messages one windowed thread.get ships for the open thread.
 * Cost grows linearly (see thread_get_scale_test.go: ~2.5 MB per 1000 turns),
 * so the open thread reads the newest window; older turns page in on demand
 * at the stream's top. */
export const MESSAGES_WINDOW = 400;
/** After a detached send, how long to wait for the turn to appear before
 * treating a busy flag with no visible turn as stale (the start failed before
 * any agent existed). */
export const DETACHED_START_GRACE_MS = 60_000;
/** Playful verbs for the setup view's Start button. */
export const START_VERBS = [
  "Brewing",
  "Noodling",
  "Wrangling",
  "Tinkering",
  "Conjuring",
  "Herding",
  "Scheming",
  "Juggling",
  "Puzzling",
  "Dreaming",
];

/** How long a visible diff waits after a finished tool call before it re-reads the working tree. */
export const DIFF_LIVE_MS = 1500;

// The jump-to-top pill appears once the stream is scrolled this far down.
export const TOP_SHOW = 240;
