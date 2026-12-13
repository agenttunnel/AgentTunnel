import { useCallback, useEffect, useRef, useState, type Dispatch, type SetStateAction } from "react";
import type { Rpc } from "../lib/rpc";
import type { MainTab, Project, ThreadState, ThreadSummary } from "../lib/appTypes";
import { useThreadScoped } from "../lib/useThreadScoped";
import { docPathFromHref } from "../lib/markdownLinks";
import { readerPath } from "../lib/markdownWrites";
import {
  EMPTY_DOC_STATE,
  closeDocument,
  collapseToSinglePane,
  hasDocument,
  normalizeDocPath,
  openDocument,
  renameDocument,
  splitSecondPane,
  type DocPane,
  type DocReaderState,
} from "../lib/markdownDocs";
import type { DocReaderEntry, MarkdownDocLike } from "../components/MarkdownViewer";

/** The Markdown document reader: which documents are open per thread, their fetched text, and the pane they show in. */
export function useDocReader({
  activeId,
  tab,
  setTab,
  status,
  turn,
  threads,
  projects,
  projectId,
  rpcRef,
  activeIdRef,
}: {
  activeId: string | null;
  tab: MainTab;
  setTab: Dispatch<SetStateAction<MainTab>>;
  status: "connecting" | "online" | "reconnecting" | "offline";
  /** The open thread's turn counter: a new turn re-arms the documents the user closed. */
  turn: ThreadState["turn"] | undefined;
  threads: ThreadSummary[];
  projects: Project[];
  projectId: string | null;
  rpcRef: { readonly current: Rpc | null };
  activeIdRef: { readonly current: string | null };
}) {
  /** The documents open in the reader, which panes show them, and whether it is split. */
  const [docs, setDocs] = useThreadScoped<DocReaderState>(activeId, EMPTY_DOC_STATE);
  /** Fetched text per thread, then per document; a missing entry is unloaded. */
  const [docEntries, setDocEntries] = useState<Record<string, Record<string, DocReaderEntry>>>({});
  // The fetch guard reads the loaded documents synchronously, off render.
  const docEntriesRef = useRef(docEntries);
  docEntriesRef.current = docEntries;
  /** Which pane a tab click or a chat link targets; the last pane clicked. */
  const [docPane, setDocPane] = useState<DocPane>(0);
  // Every path link in the app opens through one context value, so it must not
  // change when pane focus does: the links would all re-render for a click that
  // only moves the caret between panes.
  const docPaneRef = useRef(docPane);
  docPaneRef.current = docPane;
  /** Bumped per document per request, so only the newest read of a path lands. */
  const docReqRef = useRef<Record<string, number>>({});
  // The streamed event handler runs from its first render's closure; this ref
  // lets it see the reader as it is now.
  const docsRef = useRef(docs);
  docsRef.current = docs;
  // Documents the user closed by hand: an agent editing one again does not
  // reopen it, so closing keeps it closed. A turn boundary clears this.
  const dismissedDocsRef = useRef<Set<string>>(new Set());
  /** Set after the auto-open callback exists; the event handler calls through it. */
  const autoOpenRef = useRef<(rawPath: string) => void>(() => {});

  /**
   * loadDoc fetches one open document. A slow read of a path that was reloaded
   * or renamed since must not overwrite the newer text, so each path counts
   * its own requests. An already-loaded document is not refetched unless asked.
   */
  const loadDoc = useCallback(
    async (id: string | null, path: string, force = false) => {
      const rpc = rpcRef.current;
      if (!rpc || !id) return;
      if (!force && docEntriesRef.current[id]?.[path]?.doc) return;
      const key = `${id}\u0000${path}`;
      const req = (docReqRef.current[key] = (docReqRef.current[key] ?? 0) + 1);
      const current = () => activeIdRef.current === id && docReqRef.current[key] === req;
      setDocEntries((prev) => ({
        ...prev,
        [id]: { ...prev[id], [path]: { doc: prev[id]?.[path]?.doc ?? null, loading: true, error: null } },
      }));
      try {
        const d = await rpc.call<MarkdownDocLike>("markdown.read", { threadId: id, path });
        if (!current()) return;
        const canonical = normalizeDocPath(d.path);
        setDocEntries((prev) => {
          const thread = { ...prev[id] };
          const entry: DocReaderEntry = { doc: d, loading: false, error: null };
          if (canonical !== path) delete thread[path];
          thread[canonical] = entry;
          return { ...prev, [id]: thread };
        });
        if (canonical !== path) {
          // A click like `../docs/plan.md` resolves through the daemon to the
          // project-relative path; retitle the tab so both spellings do not
          // become two.
          setDocs((prev) => renameDocument(prev, path, canonical));
        }
      } catch (e) {
        if (current()) {
          setDocEntries((prev) => ({
            ...prev,
            [id]: {
              ...prev[id],
              // A failed reload keeps the text already on screen; the reader
              // shows the error over it rather than blanking the page.
              [path]: {
                doc: prev[id]?.[path]?.doc ?? null,
                loading: false,
                error: e instanceof Error ? e.message : String(e),
              },
            },
          }));
        }
      }
    },
    [setDocs],
  );

  /** openDoc shows a document in `pane` (the focused pane by default) and reads it. */
  const openDoc = useCallback(
    (path: string, pane: DocPane = docPaneRef.current) => {
      const canonical = normalizeDocPath(path);
      if (canonical === "") return;
      // A lone pane has no second place to put a document, even if the last
      // thread left the focus there.
      const target = pane === 1 && !docsRef.current.split ? 0 : pane;
      setDocs((prev) => openDocument(prev, canonical, target));
      setDocPane(target);
      setTab("doc");
      loadDoc(activeIdRef.current, canonical).catch(() => undefined);
    },
    [loadDoc, setDocs, setTab],
  );
  const openChatDoc = useCallback(
    (href: string) => openDoc(docPathFromHref(href)),
    [openDoc],
  );
  const reloadDoc = useCallback(
    (path: string) => loadDoc(activeIdRef.current, path, true).catch(() => undefined),
    [loadDoc],
  );
  const closeDoc = useCallback(
    (path: string) => {
      const id = activeIdRef.current;
      if (id) dismissedDocsRef.current.add(`${id}\u0000${path}`);
      setDocs((prev) => closeDocument(prev, path));
      if (!id) return;
      setDocEntries((prev) => {
        const thread = prev[id];
        if (!thread || !(path in thread)) return prev;
        const next = { ...thread };
        delete next[path];
        return { ...prev, [id]: next };
      });
    },
    [setDocs],
  );
  const splitDoc = useCallback(() => {
    setDocs((prev) => splitSecondPane(prev));
    setDocPane(1);
  }, [setDocs]);
  const collapseDoc = useCallback(() => {
    setDocs((prev) => collapseToSinglePane(prev));
    setDocPane(0);
  }, [setDocs]);

  /**
   * autoOpenDoc surfaces a markdown file an agent wrote. It opens in the main
   * pane, which also pulls the reader to the front: markdown is the product's
   * first language, so a produced document is meant to be read, not hunted for.
   * A file the user closed by hand stays closed until the next turn.
   */
  const autoOpenDoc = useCallback(
    (rawPath: string) => {
      const threadId = activeIdRef.current;
      if (!threadId) return;
      const summary = threads.find((t) => t.id === threadId);
      const path = readerPath(rawPath, {
        worktree: summary?.worktree?.path,
        project: projects.find((p) => p.id === (summary?.projectId ?? projectId))?.path,
      });
      if (!path || dismissedDocsRef.current.has(`${threadId}\u0000${path}`)) return;
      if (hasDocument(docsRef.current, path)) {
        // Already open: refresh it in place so the edit's result is what
        // shows, wherever the reader is.
        loadDoc(threadId, path, true).catch(() => undefined);
        return;
      }
      setDocs((prev) => openDocument(prev, path, 0));
      setDocPane(0);
      setTab("doc");
      loadDoc(threadId, path).catch(() => undefined);
    },
    [loadDoc, projects, projectId, setDocs, setTab, threads],
  );
  autoOpenRef.current = autoOpenDoc;

  // A new turn re-arms the documents the user closed: an agent revising one
  // in the new turn may surface it again.
  useEffect(() => {
    const id = activeIdRef.current;
    if (!id) return;
    const prefix = `${id}\u0000`;
    for (const key of dismissedDocsRef.current) {
      if (key.startsWith(prefix)) dismissedDocsRef.current.delete(key);
    }
  }, [turn, activeId]);

  // The reader's panes load once the RPC is up. A document persisted as the
  // open tab fetches after a reconnect; the rest are already in memory.
  const docPaneEntries = docs.panes;
  useEffect(() => {
    if (tab !== "doc" || status !== "online") return;
    for (const path of docPaneEntries) {
      if (path) loadDoc(activeId, path).catch(() => undefined);
    }
  }, [tab, status, activeId, docPaneEntries, loadDoc]);

  // Closing the last document leaves nothing for the Docs tab to show.
  useEffect(() => {
    if (tab === "doc" && docs.open.length === 0) setTab("chat");
  }, [tab, docs.open.length, setTab]);

  // Pane focus is a layout concern, not a per-thread one: a new thread starts
  // on the main pane.
  useEffect(() => {
    setDocPane(0);
  }, [activeId]);

  return {
    docs,
    docEntries,
    docPane,
    setDocPane,
    openDoc,
    openChatDoc,
    reloadDoc,
    closeDoc,
    splitDoc,
    collapseDoc,
    autoOpenRef,
  };
}
