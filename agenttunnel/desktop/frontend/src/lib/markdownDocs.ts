/**
 * The markdown reader's document model. Markdown is the first language of
 * AgentTunnel, so the reader holds many documents at once: a tab strip of open
 * files and two side-by-side panes for reading a pair in parallel. Everything
 * here is pure so the reader UI, the auto-open path, and the tests share one
 * definition of what is open and which pane shows it.
 */

import { isMarkdownPath } from "./markdownLinks";

export { isMarkdownPath };

/** One markdown document as the daemon's markdown.read returns it. */
export type MarkdownDoc = { path: string; size: number; text: string };

/** Pane 0 is the main pane; pane 1 is the second reading pane shown while split. */
export type DocPane = 0 | 1;

export type DocReaderState = {
  /** Documents open in the reader, in tab order. */
  open: string[];
  /** What each pane shows. Pane 1 is null while not split. */
  panes: [string | null, string | null];
  /** Whether the second pane is shown beside the first. */
  split: boolean;
};

export const EMPTY_DOC_STATE: DocReaderState = { open: [], panes: [null, null], split: false };

/** The file name a tab shows; the full path stays in the tab's title. */
export function docBasename(path: string): string {
  const at = Math.max(path.lastIndexOf("/"), path.lastIndexOf("\\"));
  return at < 0 ? path : path.slice(at + 1);
}

/** True when the document is open in the reader (in either pane or idle in the tab strip). */
export function hasDocument(state: DocReaderState, path: string): boolean {
  return state.open.includes(path);
}

/**
 * settle restores the model's invariants after an edit: panes only name open
 * documents, the two panes never show the same document, and the split exists
 * only while a distinct second pane does.
 */
function settle(state: DocReaderState): DocReaderState {
  const valid = (path: string | null) => (path !== null && state.open.includes(path) ? path : null);
  let main = valid(state.panes[0]);
  let second = valid(state.panes[1]);
  if (main === null && state.open.length > 0) main = state.open[0];
  if (second === main) second = state.open.find((p) => p !== main) ?? null;
  const split = state.split && main !== null && second !== null;
  return { open: state.open, panes: [main, split ? second : null], split };
}

/** Adds path to the open list if it is new, preserving tab order. */
function withOpen(state: DocReaderState, path: string): string[] {
  return state.open.includes(path) ? state.open : [...state.open, path];
}

/**
 * openDocument adds path to the reader and shows it in `pane`. A second pane
 * needs a distinct main document to sit beside; asking to show a lone
 * document in pane 1 makes it the main one instead.
 */
export function openDocument(state: DocReaderState, path: string, pane: DocPane = 0): DocReaderState {
  if (path === "") return state;
  const open = withOpen(state, path);
  if (pane === 1 && open.length > 1 && state.panes[0] !== null) {
    const main = state.panes[0];
    if (main === path) {
      // Asking for the main document in the second pane swaps the pair, so
      // clicked tabs always land where the focused pane is.
      if (state.panes[1] === null) return state;
      return settle({ open, panes: [state.panes[1], path], split: true });
    }
    return settle({ open, panes: [main, path], split: true });
  }
  return settle({ open, panes: [path, state.panes[1]], split: state.split });
}

/** closeDocument removes a document from the tabs and every pane showing it.
 * A pane that was showing it takes the neighbouring tab, or empties. */
export function closeDocument(state: DocReaderState, path: string): DocReaderState {
  const at = state.open.indexOf(path);
  if (at < 0) return state;
  const open = state.open.filter((p) => p !== path);
  const neighbour = open.length === 0 ? null : open[Math.min(at, open.length - 1)];
  const main = state.panes[0] === path ? neighbour : state.panes[0];
  const second = state.panes[1] === path ? neighbour : state.panes[1];
  return settle({ open, panes: [main, second], split: state.split });
}

/**
 * renameDocument swaps a path for the canonical one the daemon returned (an
 * absolute or `..`-relative click resolves to a project-relative path). The
 * open list is deduped, so two spellings of one file never become two tabs.
 */
export function renameDocument(state: DocReaderState, from: string, to: string): DocReaderState {
  if (from === to || !state.open.includes(from)) return state;
  const open: string[] = [];
  for (const path of state.open) {
    const next = path === from ? to : path;
    if (!open.includes(next)) open.push(next);
  }
  const swap = (path: string | null) => (path === from ? to : path);
  return settle({ open, panes: [swap(state.panes[0]), swap(state.panes[1])], split: state.split });
}

/** splitSecondPane shows a second document beside the main one. Without a
 * named file it picks the first open document that is not already the main. */
export function splitSecondPane(state: DocReaderState, path?: string): DocReaderState {
  const main = state.panes[0];
  if (state.open.length < 2 || main === null) return state;
  const second =
    path !== undefined && state.open.includes(path) && path !== main
      ? path
      : state.open.find((p) => p !== main);
  if (second === undefined) return state;
  return { open: state.open, panes: [main, second], split: true };
}

/** collapseToSinglePane hides the second pane; its document stays open as a tab. */
export function collapseToSinglePane(state: DocReaderState): DocReaderState {
  return settle({ open: state.open, panes: [state.panes[0], null], split: false });
}

/** setPaneDocument fills one pane with an already-open or new document. */
export function setPaneDocument(state: DocReaderState, pane: DocPane, path: string): DocReaderState {
  return openDocument(state, path, pane);
}

/**
 * normalizeDocPath lexically cleans a path reference the way a file system
 * would, so `docs/../README.md` and `./README.md` name the same tab. It does
 * not touch the file system; the daemon remains the authority on containment.
 */
export function normalizeDocPath(path: string): string {
  const slashed = path.trim().replace(/\\/g, "/");
  if (slashed === "") return "";
  const absolute = slashed.startsWith("/");
  const drive = /^[A-Za-z]:\//.test(slashed);
  const parts: string[] = [];
  const body = drive ? slashed.slice(3) : slashed;
  for (const segment of body.split("/")) {
    if (segment === "" || segment === ".") continue;
    if (segment === "..") {
      if (parts.length > 0 && parts[parts.length - 1] !== "..") parts.pop();
      else if (!absolute && !drive) parts.push("..");
      continue;
    }
    parts.push(segment);
  }
  const joined = parts.join("/");
  if (drive) return `${slashed.slice(0, 2)}/${joined}`;
  if (absolute) return `/${joined}`;
  return joined === "" ? "." : joined;
}

/** Tools whose successful run writes a file the reader may show. */
const WRITE_CALL = /write|edit|patch|apply|create|replace|modify|save|insert|update/i;
/** Tools that change the tree without producing a readable file. */
const NON_PRODUCING = /delete|remove|grep|search|read|list|find/i;

/**
 * isMarkdownWriteCall reports whether a structured tool call produces a
 * markdown file. Reading, searching, or deleting a .md path is not producing
 * one; the harnesses name their write tools Write, Edit, MultiEdit,
 * apply_patch, patch, write_file, str_replace_editor and the like.
 */
export function isMarkdownWriteCall(name: string | undefined, path: string | undefined): boolean {
  if (!name || !path) return false;
  if (NON_PRODUCING.test(name)) return false;
  return WRITE_CALL.test(name) && isMarkdownPath(path);
}

/** One run of plain text, or a markdown path to render as a link. */
export type PathPart = { text: string; path?: string };

/**
 * Plain-text surfaces carry paths too: tool cards, log lines, review notes,
 * task titles. The pattern accepts project-relative and absolute paths with
 * either slash, but stops at whitespace, quotes, and a trailing line number.
 * `..` and drive paths are rewritten to the reader's slash form.
 */
const PLAIN_MD_PATH =
  /(?<![\w./:@~+\\-])((?:[A-Za-z]:[\\/]|[\\/])?(?:[\w@+.-]+[\\/])*[\w@+.-]+\.(?:md|markdown))(?![\w/\\-]|\.\w)/gi;

/** isPlausiblePath rejects domain-shaped references (`github.com/a/b.md`)
 * while keeping single-segment files (`README.md`) and absolute paths. */
function isPlausiblePath(path: string): boolean {
  const normalized = path.replace(/\\/g, "/");
  if (normalized.startsWith("/") || /^[A-Za-z]:\//.test(normalized)) return true;
  const segments = normalized.replace(/^(?:\.{1,2}\/)+/, "").split("/");
  return segments.length === 1 || !segments[0].includes(".");
}

/**
 * splitMarkdownPaths breaks plain text into runs and markdown file references.
 * Surfaces that render plain text wrap the references in a link to the reader;
 * Markdown-rendered prose uses remarkMarkdownPaths instead.
 */
export function splitMarkdownPaths(text: string): PathPart[] {
  const parts: PathPart[] = [];
  let last = 0;
  for (const match of text.matchAll(PLAIN_MD_PATH)) {
    const raw = match[1];
    if (!isPlausiblePath(raw)) continue;
    const at = match.index ?? 0;
    if (at > last) parts.push({ text: text.slice(last, at) });
    parts.push({ text: raw, path: normalizeDocPath(raw) });
    last = at + match[0].length;
  }
  if (last < text.length) parts.push({ text: text.slice(last) });
  return last === 0 ? [{ text }] : parts;
}
