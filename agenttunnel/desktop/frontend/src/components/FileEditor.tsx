import { memo, useCallback, useEffect, useMemo, useRef, useState, type KeyboardEvent } from "react";
import type { Rpc } from "../lib/rpc";
import { glyphOf } from "../lib/editorLangs";
import { CodeEditor } from "./CodeEditor";
import { PathText } from "./PathText";

// Mirrors internal/fileedit: one directory level per fs.list call, and text
// documents only. Listings are lazy, so a tree only ever holds what is expanded.
export type FsEntry = { name: string; path: string; dir: boolean; size?: number };
type FsListing = { entries: FsEntry[]; truncated?: boolean };
type FsDocument = { path: string; text: string; size: number; hash: string };

type DirState = { loading?: boolean; entries?: FsEntry[]; truncated?: boolean; error?: string };
// text is the editor buffer; doc.text is what is on disk as far as we know.
// Dirty means the two differ. rev bumps when the buffer is reset from disk so
// the CodeMirror instance remounts with the new content.
type OpenFile = { doc: FsDocument; text: string; rev: number; saving?: boolean; error?: string };

// more is set on the "show more" row that follows a folder's first PAGE entries.
type Row = {
  key: string;
  depth: number;
  entry?: FsEntry;
  note?: string;
  err?: boolean;
  more?: { dir: string; hidden: number };
};

const ROOT = "";
// PAGE bounds the rows one folder renders. A folder can list up to the server's
// 2000-entry cap; rendering all of them is what makes the tree slow, so the
// rest sit behind a "show more" row.
const PAGE = 200;

function errorText(e: unknown): string {
  return e instanceof Error ? e.message : String(e);
}

function baseName(path: string): string {
  return path.split("/").pop() || path;
}

function Chevron({ open }: { open: boolean }) {
  return (
    <svg
      className={`tree-chev${open ? " open" : ""}`}
      viewBox="0 0 24 24"
      width="12"
      height="12"
      fill="none"
      stroke="currentColor"
      strokeWidth="2.4"
      strokeLinecap="round"
      strokeLinejoin="round"
      aria-hidden="true"
    >
      <polyline points="9 6 15 12 9 18" />
    </svg>
  );
}

/** FileGlyph is a file's small colored badge; every file gets one. */
function FileGlyph({ path }: { path: string }) {
  const g = glyphOf(path);
  return (
    <span className={`fi fi-${g.kind}`} aria-hidden="true">
      {g.text}
    </span>
  );
}

const FileTree = memo(function FileTree({
  rows,
  expanded,
  selected,
  onToggle,
  onOpen,
  onMore,
}: {
  rows: Row[];
  expanded: Set<string>;
  selected: string | null;
  onToggle: (path: string) => void;
  onOpen: (path: string) => void;
  onMore: (dir: string) => void;
}) {
  return (
    <>
      {rows.map((row) => {
        const pad = { paddingLeft: 8 + row.depth * 14 };
        const e = row.entry;
        if (row.more) {
          const { dir, hidden } = row.more;
          return (
            <div key={row.key} className="tree-row note more" style={pad} role="button" onClick={() => onMore(dir)}>
              <span className="tree-spacer" />
              <span className="tree-name">Show {Math.min(PAGE, hidden)} more ({hidden} hidden)</span>
            </div>
          );
        }
        if (!e) {
          return (
            <div key={row.key} className={`tree-row note${row.err ? " err-text" : ""}`} style={pad}>
              <span className="tree-spacer" />
              <span className="tree-name">{row.note}</span>
            </div>
          );
        }
        if (e.dir) {
          return (
            <div
              key={row.key}
              className="tree-row"
              style={pad}
              role="treeitem"
              aria-expanded={expanded.has(e.path)}
              onClick={() => onToggle(e.path)}
            >
              <Chevron open={expanded.has(e.path)} />
              <span className="tree-name dir">{e.name}</span>
            </div>
          );
        }
        return (
          <div
            key={row.key}
            className={`tree-row${selected === e.path ? " sel" : ""}`}
            style={pad}
            role="treeitem"
            onClick={() => onOpen(e.path)}
          >
            <FileGlyph path={e.path} />
            <span className="tree-name">{e.name}</span>
          </div>
        );
      })}
    </>
  );
});

/** Each thread's place in the Files tab, kept for the session: the editor
 * remounts per thread, and coming back should land where you were. */
const places = new Map<
  string,
  { expanded: string[]; selected: string | null; order: string[]; scroll: number }
>();

/** The folders above a path: "a/b/c.ts" gives "a" and "a/b". */
function ancestors(path: string): string[] {
  const parts = path.split("/").slice(0, -1);
  return parts.map((_, i) => parts.slice(0, i + 1).join("/"));
}

export function FileEditor({
  rpc,
  threadId,
  active,
  reveal,
}: {
  rpc: Rpc | null;
  threadId: string;
  active: boolean;
  /** A file to open (from the palette); a new seq opens it again. */
  reveal?: { path: string; seq: number } | null;
}) {
  const [place] = useState(() => places.get(threadId));
  const [dirs, setDirs] = useState<Record<string, DirState>>({});
  const [expanded, setExpanded] = useState<Set<string>>(() => new Set(place?.expanded));
  const [selected, setSelected] = useState<string | null>(place?.selected ?? null);
  const [open, setOpen] = useState<Record<string, OpenFile>>({});
  // order is the tab bar: the files opened, in the order they were opened.
  const [order, setOrder] = useState<string[]>(() => place?.order ?? []);
  const [opening, setOpening] = useState<string | null>(null);
  const [openError, setOpenError] = useState<string | null>(null);
  // A dirty tab's ✕ asks once, then discards: the click is not lost over it.
  const [confirmClose, setConfirmClose] = useState<string | null>(null);
  // shown is how many entries each folder renders; absent means PAGE.
  const [shown, setShown] = useState<Record<string, number>>({});
  // Ref mirrors let async callbacks and the editor's key handler read the
  // latest files without re-creating callbacks on every keystroke. inFlight
  // stops a second click from starting a second read of the same file.
  const openRef = useRef(open);
  openRef.current = open;
  const inFlight = useRef(new Set<string>());

  const loadDir = useCallback(
    async (path: string) => {
      if (!rpc) return;
      setDirs((prev) => ({ ...prev, [path]: { loading: true } }));
      try {
        const res = await rpc.call<FsListing>("fs.list", { threadId, path });
        setDirs((prev) => ({ ...prev, [path]: { entries: res.entries, truncated: res.truncated } }));
      } catch (e) {
        setDirs((prev) => ({ ...prev, [path]: { error: errorText(e) } }));
      }
    },
    [rpc, threadId],
  );

  // Load the root once the view is shown, and each directory the first time it
  // is expanded. Refresh clears dirs, which re-runs this for everything open.
  useEffect(() => {
    if (!active || !rpc) return;
    for (const path of [ROOT, ...expanded]) {
      if (!dirs[path]) loadDir(path);
    }
  }, [active, rpc, expanded, dirs, loadDir]);

  const toggleDir = useCallback((path: string) => {
    setExpanded((prev) => {
      const next = new Set(prev);
      if (next.has(path)) next.delete(path);
      else next.add(path);
      return next;
    });
  }, []);

  const rows = useMemo(() => {
    const out: Row[] = [];
    const walk = (dir: string, depth: number) => {
      const st = dirs[dir];
      if (!st || st.loading) {
        out.push({ key: `load:${dir}`, depth, note: "Loading…" });
        return;
      }
      if (st.error) {
        out.push({ key: `err:${dir}`, depth, note: st.error, err: true });
        return;
      }
      const list = st.entries ?? [];
      const limit = shown[dir] ?? PAGE;
      for (const entry of list.slice(0, limit)) {
        out.push({ key: entry.path, depth, entry });
        if (entry.dir && expanded.has(entry.path)) walk(entry.path, depth + 1);
      }
      if (list.length > limit) {
        out.push({ key: `more:${dir}`, depth, more: { dir, hidden: list.length - limit } });
      }
      if (st.truncated) out.push({ key: `trunc:${dir}`, depth, note: "Listing truncated" });
    };
    walk(ROOT, 0);
    return out;
  }, [dirs, expanded, shown]);

  const showMore = useCallback((dir: string) => {
    setShown((prev) => ({ ...prev, [dir]: (prev[dir] ?? PAGE) + PAGE }));
  }, []);

  const openFile = useCallback(
    async (path: string) => {
      setSelected(path);
      setConfirmClose(null);
      setOpenError(null);
      setOrder((prev) => (prev.includes(path) ? prev : [...prev, path]));
      if (openRef.current[path] || !rpc || inFlight.current.has(path)) return;
      inFlight.current.add(path);
      setOpening(path);
      try {
        const doc = await rpc.call<FsDocument>("fs.read", { threadId, path });
        setOpen((prev) => (prev[path] ? prev : { ...prev, [path]: { doc, text: doc.text, rev: 0 } }));
      } catch (e) {
        setOpenError(errorText(e));
      } finally {
        inFlight.current.delete(path);
        setOpening((cur) => (cur === path ? null : cur));
      }
    },
    [rpc, threadId],
  );

  // Closing picks the neighbor tab; a dirty buffer asks once before discarding.
  const closeTab = useCallback(
    (path: string) => {
      const file = openRef.current[path];
      if (file && file.text !== file.doc.text && confirmClose !== path) {
        setConfirmClose(path);
        return;
      }
      setConfirmClose((cur) => (cur === path ? null : cur));
      setOpen((prev) => {
        const next = { ...prev };
        delete next[path];
        return next;
      });
      setOrder((prev) => {
        const i = prev.indexOf(path);
        const next = prev.filter((p) => p !== path);
        setSelected((sel) => (sel === path ? next[Math.min(i, next.length - 1)] ?? null : sel));
        return next;
      });
    },
    [confirmClose],
  );

  const setText = useCallback((path: string, text: string) => {
    setOpen((prev) => ({ ...prev, [path]: { ...prev[path], text } }));
  }, []);

  const saveFile = useCallback(
    async (path: string) => {
      const f = openRef.current[path];
      if (!rpc || !f || f.saving || f.text === f.doc.text) return;
      const sent = f.text;
      setOpen((prev) => ({ ...prev, [path]: { ...prev[path], saving: true, error: undefined } }));
      try {
        const saved = await rpc.call<FsDocument>("fs.write", { threadId, path, text: sent, hash: f.doc.hash });
        setOpen((prev) => ({
          ...prev,
          [path]: { ...prev[path], saving: false, doc: { path, text: sent, size: saved.size, hash: saved.hash } },
        }));
      } catch (e) {
        setOpen((prev) => ({ ...prev, [path]: { ...prev[path], saving: false, error: errorText(e) } }));
      }
    },
    [rpc, threadId],
  );

  // Revert re-reads from disk and drops the buffer. It is the only way out of
  // a conflict (the file changed under an edit), so it is always offered.
  const revertFile = useCallback(
    async (path: string) => {
      if (!rpc) return;
      try {
        const doc = await rpc.call<FsDocument>("fs.read", { threadId, path });
        setOpen((prev) => ({
          ...prev,
          [path]: { doc, text: doc.text, rev: (prev[path]?.rev ?? 0) + 1 },
        }));
        setOpenError(null);
      } catch (e) {
        setOpenError(errorText(e));
      }
    },
    [rpc, threadId],
  );

  // Remember the place; reopen the files it had open and the tree's scroll.
  const treeRef = useRef<HTMLDivElement>(null);
  const scrollRef = useRef(place?.scroll ?? 0);
  useEffect(() => {
    places.set(threadId, { expanded: [...expanded], selected, order, scroll: scrollRef.current });
  }, [threadId, expanded, selected, order]);
  const restored = useRef(false);
  useEffect(() => {
    if (!active || restored.current) return;
    restored.current = true;
    for (const path of order) void openFile(path);
  }, [active, order, openFile]);
  useEffect(() => {
    const el = treeRef.current;
    if (active && el && scrollRef.current > 0 && el.scrollTop === 0) el.scrollTop = scrollRef.current;
  }, [active, rows]);

  const revealSeq = useRef(0);
  useEffect(() => {
    if (!reveal || reveal.seq === revealSeq.current) return;
    revealSeq.current = reveal.seq;
    setExpanded((prev) => {
      const up = ancestors(reveal.path).filter((d) => !prev.has(d));
      return up.length ? new Set([...prev, ...up]) : prev;
    });
    void openFile(reveal.path);
  }, [reveal, openFile]);

  const refresh = useCallback(() => setDirs({}), []);

  const saveSelected = useCallback(() => {
    if (selected) void saveFile(selected);
  }, [selected, saveFile]);

  // Cmd/Ctrl+S from the tree or toolbar. The editor's own Mod-s binding runs
  // first and calls preventDefault, so this skips that keystroke.
  const onKeyDown = (e: KeyboardEvent<HTMLDivElement>) => {
    if (e.defaultPrevented) return;
    if ((e.metaKey || e.ctrlKey) && !e.altKey && !e.shiftKey && e.key.toLowerCase() === "s") {
      e.preventDefault();
      saveSelected();
    }
  };

  const cur = selected ? open[selected] : undefined;
  const dirty = (path: string) => {
    const f = open[path];
    return !!f && f.text !== f.doc.text;
  };

  return (
    <div className="files-view" onKeyDown={onKeyDown}>
      <div className="files-tree-pane">
        <div className="panel-bar">
          <span className="chat-title">Files</span>
          <button onClick={refresh} disabled={!rpc}>
            Refresh
          </button>
        </div>
        <div
          className="files-tree"
          role="tree"
          ref={treeRef}
          onScroll={(e) => {
            scrollRef.current = e.currentTarget.scrollTop;
            places.set(threadId, { expanded: [...expanded], selected, order, scroll: scrollRef.current });
          }}
        >
          <FileTree
            rows={rows}
            expanded={expanded}
            selected={selected}
            onToggle={toggleDir}
            onOpen={openFile}
            onMore={showMore}
          />
        </div>
      </div>
      <div className="files-editor-pane">
        {order.length > 0 && (
          <div className="files-tabs" role="tablist" aria-label="Open files">
            {order.map((p) => {
              const isDirty = dirty(p);
              const asking = confirmClose === p;
              return (
                <div
                  key={p}
                  role="tab"
                  aria-selected={p === selected}
                  className={`file-tab${p === selected ? " on" : ""}`}
                  onClick={() => setSelected(p)}
                  title={p}
                >
                  <FileGlyph path={p} />
                  <span className="file-tab-name">{baseName(p)}</span>
                  {isDirty && <span className="file-tab-dirty" title="Unsaved changes">●</span>}
                  <button
                    type="button"
                    className={`file-tab-x${asking ? " ask" : ""}`}
                    aria-label={asking ? "Discard changes and close" : `Close ${p}`}
                    title={asking ? "Unsaved changes — click again to discard" : "Close"}
                    onClick={(e) => {
                      e.stopPropagation();
                      closeTab(p);
                    }}
                  >
                    {asking ? "!" : "✕"}
                  </button>
                </div>
              );
            })}
          </div>
        )}
        {!cur && (
          <p className={`hint${openError ? " err-text" : ""}`}>
            {opening ? `Opening ${opening}…` : openError ?? "Select a file to edit. Cmd/Ctrl+S saves."}
          </p>
        )}
        {cur && selected && (
          <>
            <div className="files-editor-head">
              <span className="path" title={selected}>
                <PathText text={selected} />
              </span>
              {dirty(selected) && (
                <span className="files-dirty" title="Unsaved changes">
                  ● unsaved
                </span>
              )}
              {cur.saving && <span className="hint">Saving…</span>}
              <span className="files-editor-actions">
                <button onClick={() => revertFile(selected)} disabled={cur.saving}>
                  Revert
                </button>
                <button onClick={() => void saveFile(selected)} disabled={!dirty(selected) || cur.saving}>
                  Save
                </button>
              </span>
            </div>
            {cur.error && <p className="hint err-text">Save failed: {cur.error}</p>}
            {openError && <p className="hint err-text">{openError}</p>}
            <CodeEditor
              key={`${selected}:${cur.rev}`}
              initial={cur.text}
              path={selected}
              onChange={(text) => setText(selected, text)}
              onSave={saveSelected}
            />
          </>
        )}
      </div>
    </div>
  );
}
