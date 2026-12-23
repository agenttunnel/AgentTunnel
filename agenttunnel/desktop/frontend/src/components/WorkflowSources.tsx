import { useCallback, useEffect, useMemo, useState, type DragEvent } from "react";
import type { Rpc } from "../lib/rpc";
import type { Deliverable } from "../lib/deliverables";
import { matchesQuery, useKnowledgeGraph, type KnowledgeNode } from "../lib/knowledge";
import { DRAG_TYPE, type DraggedSource } from "../lib/workflow";

/** The panel draws at most this many cards; a narrower search shows the rest. */
const CAP = 100;

/** startDrag puts a card's source on the drag; the canvas turns it into a context node. */
function startDrag(e: DragEvent, d: DraggedSource) {
  e.dataTransfer.setData(DRAG_TYPE, JSON.stringify(d));
  e.dataTransfer.effectAllowed = "copy";
}

/** cardProps makes a source row draggable onto the canvas, and a click or Enter adds it as context. */
function cardProps(d: DraggedSource, onAdd: (d: DraggedSource) => void) {
  return {
    draggable: true,
    tabIndex: 0,
    title: "Click to add as context, or drag onto the canvas",
    onDragStart: (e: DragEvent) => startDrag(e, d),
    onClick: () => onAdd(d),
    onKeyDown: (e: React.KeyboardEvent) => {
      if (e.key === "Enter") onAdd(d);
    },
  };
}

/**
 * WorkflowSources lists the knowledge cards and deliverables a workflow can use
 * as context. Click one, or drag it onto the canvas, to add it as a context node. It reads
 * only while the editor is open; deliverables load once and refresh on demand.
 */
export function WorkflowSources({
  rpc,
  threads,
  onAdd,
  onOpenThread,
}: {
  rpc: Rpc | null;
  threads: { id: string; title: string }[];
  onAdd: (d: DraggedSource) => void;
  onOpenThread: (threadId: string) => void;
}) {
  const [tab, setTab] = useState<"knowledge" | "deliverable">("knowledge");
  const [query, setQuery] = useState("");
  return (
    <aside className="wf-sources" aria-label="Context sources">
      <div className="wf-src-tabs" role="tablist">
        <button role="tab" aria-selected={tab === "knowledge"} onClick={() => setTab("knowledge")}>
          Knowledge
        </button>
        <button role="tab" aria-selected={tab === "deliverable"} onClick={() => setTab("deliverable")}>
          Deliverables
        </button>
      </div>
      <input
        className="wf-src-search"
        placeholder="Search"
        aria-label="Search sources"
        value={query}
        onChange={(e) => setQuery(e.target.value)}
      />
      {tab === "knowledge" ? (
        <KnowledgeCards rpc={rpc} query={query} onAdd={onAdd} />
      ) : (
        <DeliverableCards rpc={rpc} threads={threads} query={query} onAdd={onAdd} onOpenThread={onOpenThread} />
      )}
    </aside>
  );
}

function KnowledgeCards({ rpc, query, onAdd }: { rpc: Rpc | null; query: string; onAdd: (d: DraggedSource) => void }) {
  const { graph, loading, error } = useKnowledgeGraph(rpc);
  const shown = useMemo(() => {
    const out: KnowledgeNode[] = [];
    for (let i = graph.nodes.length - 1; i >= 0 && out.length < CAP; i--) {
      if (matchesQuery(graph.nodes[i], query)) out.push(graph.nodes[i]);
    }
    return out;
  }, [graph.nodes, query]);
  return (
    <ul className="wf-src-list">
      {error && <li className="wf-error">{error}</li>}
      {!error && shown.length === 0 && <li className="hint">{loading ? "Loading…" : "No cards."}</li>}
      {shown.map((n) => (
        <li
          key={n.id}
          className="wf-src-card"
          {...cardProps({ source: { type: "knowledge", ref: n.id }, label: n.title }, onAdd)}
        >
          <span className={`kg-kind kg-kind-${n.kind}`}>{n.kind}</span>
          <span className="wf-src-title">{n.title}</span>
          {n.summary && <span className="wf-src-summary">{n.summary}</span>}
        </li>
      ))}
    </ul>
  );
}

function DeliverableCards({
  rpc,
  threads,
  query,
  onAdd,
  onOpenThread,
}: {
  rpc: Rpc | null;
  threads: { id: string; title: string }[];
  query: string;
  onAdd: (d: DraggedSource) => void;
  onOpenThread: (threadId: string) => void;
}) {
  const [items, setItems] = useState<Deliverable[] | null>(null);
  const [error, setError] = useState<string | null>(null);
  const titles = useMemo(() => new Map(threads.map((t) => [t.id, t.title])), [threads]);

  const load = useCallback(async () => {
    if (!rpc) return;
    try {
      setItems((await rpc.call<{ deliverables: Deliverable[] }>("deliverable.list")).deliverables);
      setError(null);
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e));
    }
  }, [rpc]);
  useEffect(() => {
    void load();
  }, [load]);

  const shown = useMemo(() => {
    const words = query.toLowerCase().split(/\s+/).filter(Boolean);
    const out: { file: Deliverable; thread: string }[] = [];
    for (const file of items ?? []) {
      const thread = titles.get(file.threadId) ?? "Untitled thread";
      const hay = `${file.name}\n${thread}`.toLowerCase();
      if (words.every((w) => hay.includes(w))) out.push({ file, thread });
      if (out.length >= CAP) break;
    }
    return out;
  }, [items, titles, query]);

  return (
    <ul className="wf-src-list">
      {error && <li className="wf-error">{error}</li>}
      {!error && shown.length === 0 && <li className="hint">{items === null ? "Loading…" : "No deliverables."}</li>}
      {shown.map(({ file, thread }) => (
        <li
          key={`${file.threadId}/${file.path}`}
          className="wf-src-card"
          {...cardProps({ source: { type: "deliverable", ref: file.path, threadId: file.threadId }, label: file.name }, onAdd)}
        >
          <span className="wf-src-title">{file.name}</span>
          <span className="wf-src-thread">
            <span className="wf-src-summary">{thread}</span>
            {/* The card adds itself as context on click or Enter; this button only opens the thread. */}
            <button
              type="button"
              className="ghost sm"
              draggable={false}
              onClick={(e) => {
                e.stopPropagation();
                onOpenThread(file.threadId);
              }}
              onKeyDown={(e) => e.stopPropagation()}
            >
              Open thread
            </button>
          </span>
        </li>
      ))}
    </ul>
  );
}
