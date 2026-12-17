import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import type { Rpc } from "../lib/rpc";
import { groupDeliverables, isHtmlDeliverable, type Deliverable } from "../lib/deliverables";
import { Markdown } from "./Markdown";
import { HtmlDocumentFrame } from "./FluidFrame";

/**
 * DeliverablesPage lists every thread's per-turn output, markdown or HTML, newest
 * first and grouped by the thread that issued it. The list is metadata only; the
 * selected file is read on demand through deliverable.read. HTML runs in a
 * sandboxed frame.
 */
export function DeliverablesPage({
  rpc,
  threads,
  onOpenThread,
}: {
  rpc: Rpc | null;
  threads: { id: string; title: string }[];
  onOpenThread: (projectId: string, threadId: string) => void;
}) {
  const [items, setItems] = useState<Deliverable[] | null>(null);
  const [selected, setSelected] = useState<Deliverable | null>(null);
  const [text, setText] = useState<string | null>(null);
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [readError, setReadError] = useState<string | null>(null);
  // Only the latest read may land, so a slow file never overwrites a newer pick.
  const readSeq = useRef(0);

  const titles = useMemo(() => new Map(threads.map((t) => [t.id, t.title])), [threads]);
  const groups = useMemo(() => groupDeliverables(items ?? []), [items]);

  const read = useCallback(
    async (item: Deliverable) => {
      if (!rpc) return;
      const seq = ++readSeq.current;
      setSelected(item);
      setText(null);
      setReadError(null);
      try {
        const doc = await rpc.call<{ text: string }>("deliverable.read", {
          threadId: item.threadId,
          path: item.path,
        });
        if (seq === readSeq.current) setText(doc.text);
      } catch (e) {
        if (seq === readSeq.current) setReadError(e instanceof Error ? e.message : String(e));
      }
    },
    [rpc],
  );

  const load = useCallback(async () => {
    if (!rpc) return;
    setLoading(true);
    setError(null);
    try {
      const next = await rpc.call<{ deliverables: Deliverable[] }>("deliverable.list");
      setItems(next.deliverables);
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e));
    } finally {
      setLoading(false);
    }
  }, [rpc]);

  useEffect(() => {
    load();
  }, [load]);

  // Show the newest deliverable until the reader picks another.
  useEffect(() => {
    if (selected === null && items && items.length > 0) void read(items[0]);
  }, [items, selected, read]);

  return (
    <div className="dv-page">
      <div className="dv-top">
        <p className="hint">
          {items === null
            ? "Loading deliverables…"
            : `${items.length} deliverable${items.length === 1 ? "" : "s"} across ${groups.length} thread${groups.length === 1 ? "" : "s"}`}
        </p>
        <button className="dv-refresh" onClick={load} disabled={loading}>
          Refresh
        </button>
      </div>
      {error && <p className="hint err-text">{error}</p>}
      {items !== null && items.length === 0 && (
        <div className="dv-empty">
          No deliverables yet. Each turn an agent finishes is saved here as markdown or HTML.
        </div>
      )}
      {items !== null && items.length > 0 && (
        <div className="dv-body">
          <nav className="dv-list" aria-label="Deliverables by thread">
            {groups.map((group) => {
              const title = titles.get(group.threadId) ?? "Untitled thread";
              return (
                <section className="dv-group" key={group.threadId}>
                  <header className="dv-group-head">
                    <span className="dv-thread" title={title}>
                      {title}
                    </span>
                    <button
                      className="dv-open"
                      onClick={() => onOpenThread(group.projectId, group.threadId)}
                    >
                      Open thread
                    </button>
                  </header>
                  <ul>
                    {group.files.map((file) => (
                      <li key={file.path}>
                        <button
                          className={`dv-file${selected?.path === file.path ? " on" : ""}`}
                          onClick={() => read(file)}
                        >
                          <span className="dv-file-name">{file.name}</span>
                          <span className="dv-file-time">
                            {new Date(file.modifiedAt).toLocaleString()}
                          </span>
                        </button>
                      </li>
                    ))}
                  </ul>
                </section>
              );
            })}
          </nav>
          <article className="dv-preview">
            {selected !== null && (
              <header className="dv-preview-head">
                <span className="dv-thread" title={selected.path}>
                  {selected.name}
                </span>
                <button
                  className="dv-open"
                  onClick={() => onOpenThread(selected.projectId, selected.threadId)}
                >
                  Open thread
                </button>
              </header>
            )}
            {selected === null ? null : readError !== null ? (
              <p className="hint err-text">{readError}</p>
            ) : text === null ? (
              <p className="hint">Reading {selected.name}…</p>
            ) : (
              isHtmlDeliverable(selected.name) ? (
                <HtmlDocumentFrame html={text} />
              ) : (
                <Markdown text={text} />
              )
            )}
          </article>
        </div>
      )}
    </div>
  );
}
