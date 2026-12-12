// The pure half of the desktop's Back and Forward: which places sit on which
// stack. The web client gets this history from the browser's URL bar
// (lib/route.ts); the desktop has no address bar, so the app keeps the stack.
// No React and no wire here, so it can be tested on its own.

/** One stop in the app: what page is showing, in which project, which thread,
 * and that thread's center tab. Generic strings, so nothing imports App types. */
export type NavPlace = {
  page: string;
  projectId: string | null;
  threadId: string | null;
  tab: string;
};

/** Oldest stops fall off first. */
export const NAV_LIMIT = 50;

export type NavStacks = { back: NavPlace[]; forward: NavPlace[] };

export const EMPTY_STACKS: NavStacks = { back: [], forward: [] };

/** Two stops are the same place: leaving and returning does not stack twice. */
export function samePlace(a: NavPlace, b: NavPlace): boolean {
  return a.page === b.page && a.projectId === b.projectId && a.threadId === b.threadId && a.tab === b.tab;
}

/** pushPlace records where the user just left, ending any forward branch, as
 * in an editor: Back, then somewhere new, drops the redo path. A repeat of the
 * stop on top of the back stack pushes nothing but still ends the branch. */
export function pushPlace(s: NavStacks, place: NavPlace): NavStacks {
  const top = s.back[s.back.length - 1];
  if (top && samePlace(top, place)) {
    return s.forward.length === 0 ? s : { back: s.back, forward: [] };
  }
  return { back: [...s.back, place].slice(-NAV_LIMIT), forward: [] };
}

/** goBack moves one stop back from `current`, parking it on forward. */
export function goBackPlace(
  s: NavStacks,
  current: NavPlace,
): { stacks: NavStacks; place: NavPlace } | null {
  if (s.back.length === 0) return null;
  const back = s.back.slice(0, -1);
  const place = s.back[s.back.length - 1];
  return { stacks: { back, forward: [current, ...s.forward] }, place };
}

/** goForward moves one stop forward from `current`, parking it on back. */
export function goForwardPlace(
  s: NavStacks,
  current: NavPlace,
): { stacks: NavStacks; place: NavPlace } | null {
  if (s.forward.length === 0) return null;
  const place = s.forward[0];
  const forward = s.forward.slice(1);
  return { stacks: { back: [...s.back, current].slice(-NAV_LIMIT), forward }, place };
}
