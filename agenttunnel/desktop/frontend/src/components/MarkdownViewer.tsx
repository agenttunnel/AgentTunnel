import { useCallback, type KeyboardEvent as ReactKeyboardEvent } from "react";
import { DocLinkContext, Markdown } from "./Markdown";
import { docPathFromHref, joinDocPath } from "../lib/markdownLinks";
import {
  docBasename,
  normalizeDocPath,
  type DocPane,
  type DocReaderState,
  type MarkdownDoc,
} from "../lib/markdownDocs";

/**
 * Markdown is AgentTunnel's first language, so the reader treats documents as
 * first-class: several are open in a tab strip, and two can be read side by
 * side in independent panes. It is dumb: App fetches the documents and owns
 * the open state. It is loaded lazily from App, so the reader code stays out of
 * the first paint. Links inside a document resolve against that document's own
 * folder, as they would on GitHub, and open in the pane showing them.
 */

export type MarkdownDocLike = MarkdownDoc;

/** One open document's load state. Missing means it has not been fetched. */
export type DocReaderEntry = {
  doc: MarkdownDocLike | null;
  loading: boolean;
  error: string | null;
};

type Props = {
  state: DocReaderState;
  entries: Record<string, DocReaderEntry>;
  /** The pane a tab click or a chat link puts its document in. */
  focusPane: DocPane;
  onFocusPane: (pane: DocPane) => void;
  /** Shows an already-open document in `pane`. */
  onSelect: (path: string, pane: DocPane) => void;
  onClose: (path: string) => void;
  onSplit: () => void;
  onCollapse: () => void;
  onReload: (path: string) => void;
  /** Receives a root-relative path, already resolved against the linking document. */
  onOpenPath: (path: string, pane: DocPane) => void;
};

/** One reading pane: its document's path bar and a body that scrolls on its own. */
function DocPaneView({
  pane,
  path,
  entry,
  focused,
  solo,
  onFocus,
  onReload,
  onOpenPath,
}: {
  pane: DocPane;
  path: string;
  entry: DocReaderEntry | undefined;
  focused: boolean;
  solo: boolean;
  onFocus: () => void;
  onReload: (path: string) => void;
  onOpenPath: (path: string, pane: DocPane) => void;
}) {
  const base = entry?.doc?.path ?? path;
  const openRelative = useCallback(
    (href: string) => onOpenPath(normalizeDocPath(joinDocPath(base, docPathFromHref(href))), pane),
    [base, onOpenPath, pane],
  );

  let body;
  if (!entry) body = <div className="empty">Loading…</div>;
  else if (entry.doc) {
    body =
      entry.doc.text.trim() === "" ? (
        <div className="empty">This file is empty.</div>
      ) : (
        <DocLinkContext.Provider value={openRelative}>
          <Markdown text={entry.doc.text} />
        </DocLinkContext.Provider>
      );
  } else if (entry.error) body = <div className="empty err-text">{entry.error}</div>;
  else if (entry.loading) body = <div className="empty">Loading…</div>;
  else body = <div className="empty">This document has not loaded yet.</div>;

  return (
    <section
      className={`doc-pane${solo ? " solo" : ""}${focused ? " focused" : ""}`}
      aria-label={solo ? "Document" : `Document pane ${pane + 1}`}
      onMouseDown={onFocus}
    >
      <div className="doc-pane-head">
        <span className="doc-view-path" title={base}>
          {base}
        </span>
        <button
          type="button"
          className="doc-pane-reload"
          onClick={() => onReload(path)}
          title="Reload this document"
          disabled={entry?.loading}
        >
          {entry?.loading ? "Loading…" : "Reload"}
        </button>
      </div>
      <div className="doc-pane-body stream">
        {entry?.error && entry.doc && (
          <div className="doc-stale" role="status">
            Could not reload: {entry.error}
          </div>
        )}
        {body}
      </div>
    </section>
  );
}

/** The tab strip: every open document, the split control, and which pane is focused. */
export default function MarkdownViewer({
  state,
  entries,
  focusPane,
  onFocusPane,
  onSelect,
  onClose,
  onSplit,
  onCollapse,
  onReload,
  onOpenPath,
}: Props) {
  const main = state.panes[0];
  const second = state.split ? state.panes[1] : null;

  return (
    <div className="doc-reader">
      <div className="doc-bar">
        <div className="doc-tabs" role="tablist" aria-label="Open documents">
          {state.open.map((path) => {
            const active = state.panes[focusPane] === path;
            const beside = state.split && state.panes[focusPane === 0 ? 1 : 0] === path;
            return (
              <div
                key={path}
                className={`doc-tab${active ? " on" : ""}${beside ? " beside" : ""}`}
                role="tab"
                aria-selected={active}
                tabIndex={0}
                title={beside ? `${path} (other pane)` : path}
                onClick={() => onSelect(path, focusPane)}
                onKeyDown={(e: ReactKeyboardEvent<HTMLDivElement>) => {
                  if (e.target !== e.currentTarget) return;
                  if (e.key === "Enter" || e.key === " ") {
                    e.preventDefault();
                    onSelect(path, focusPane);
                  }
                }}
              >
                <span className="doc-tab-name">{docBasename(path)}</span>
                <button
                  type="button"
                  className="tab-x"
                  title="Close document"
                  aria-label={`Close ${path}`}
                  onClick={(e) => {
                    e.stopPropagation();
                    onClose(path);
                  }}
                >
                  ×
                </button>
              </div>
            );
          })}
        </div>
        {state.open.length > 1 && (
          <button
            type="button"
            className="doc-split"
            onClick={state.split ? onCollapse : onSplit}
            title={state.split ? "Show one document at a time" : "Read two documents side by side"}
          >
            {state.split ? "Single pane" : "Split"}
          </button>
        )}
      </div>
      <div className="doc-panes">
        {main !== null && (
          <DocPaneView
            pane={0}
            path={main}
            entry={entries[main]}
            focused={!second || focusPane === 0}
            solo={second === null}
            onFocus={() => onFocusPane(0)}
            onReload={onReload}
            onOpenPath={onOpenPath}
          />
        )}
        {second !== null && (
          <DocPaneView
            pane={1}
            path={second}
            entry={entries[second]}
            focused={focusPane === 1}
            solo={false}
            onFocus={() => onFocusPane(1)}
            onReload={onReload}
            onOpenPath={onOpenPath}
          />
        )}
      </div>
    </div>
  );
}
