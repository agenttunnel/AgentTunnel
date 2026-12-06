import { isMarkdownWriteCall, isMarkdownPath, normalizeDocPath } from "./markdownDocs";

/**
 * Watches the thread's streamed tool calls and reports each markdown file a
 * run produces. Harnesses send a call and its result as separate lines sharing
 * an id: the call names the tool and path, the result carries only the final
 * status. The tracker keeps the call's identity until the result lands, then
 * decides once. A harness that reports the call only when finished (Codex's
 * apply_patch) still works: the single line carries its own path.
 */

export type TrackedToolCall = {
  id: string;
  name?: string;
  path?: string;
  status: string;
};

type Known = { name?: string; path?: string };

export type MarkdownWriteTracker = {
  /** Observes one tool line. Returns the produced markdown path, or null. */
  observe: (agentId: string, tool: TrackedToolCall) => string | null;
};

export function createMarkdownWriteTracker(): MarkdownWriteTracker {
  // Keyed per agent: two agents may reuse a tool id.
  const known = new Map<string, Known>();
  const key = (agentId: string, id: string) => `${agentId}\u0000${id}`;
  return {
    observe(agentId, tool) {
      const k = key(agentId, tool.id);
      const prior = known.get(k);
      const name = tool.name ?? prior?.name;
      const path = tool.path ?? prior?.path;
      if (tool.status === "running") {
        if (name !== undefined || path !== undefined) known.set(k, { name, path });
        return null;
      }
      known.delete(k);
      if (tool.status !== "done" || !isMarkdownWriteCall(name, path)) return null;
      return normalizeDocPath(path as string);
    },
  };
}

/** The thread's project roots, used to turn an absolute tool path into the
 * root-relative path the reader reads. A path outside both is not shown. */
export type ProjectRoots = { worktree?: string | null; project?: string | null };

/**
 * readerPath decides whether a produced path can be opened in this thread's
 * reader. Root-relative paths pass through, except escapes (`../`) that the
 * daemon would refuse; absolute paths must sit beneath the thread's worktree
 * or project, and are rewritten relative to it.
 */
export function readerPath(path: string, roots: ProjectRoots): string | null {
  const slashed = path.trim().replace(/\\/g, "/");
  if (slashed === "" || !isMarkdownPath(slashed)) return null;
  const normalized = normalizeDocPath(slashed);
  if (normalized === "") return null;
  if (!normalized.startsWith("/") && !/^[A-Za-z]:\//.test(normalized)) {
    if (normalized === ".." || normalized.startsWith("../")) return null;
    return normalized;
  }
  for (const root of [roots.worktree, roots.project]) {
    if (!root) continue;
    const base = normalizeDocPath(root);
    if (normalized === base) return null;
    if (normalized.startsWith(`${base}/`)) return normalizeDocPath(normalized.slice(base.length + 1));
  }
  return null;
}
