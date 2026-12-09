import { memo, useEffect, useMemo, useState } from "react";
import type { Rpc } from "../lib/rpc";
import {
  matchesQuery,
  useKnowledgeGraph,
  type KnowledgeEdge,
  type KnowledgeNode,
} from "../lib/knowledge";
import { Markdown } from "./Markdown";

/** The page draws at most this many cards; a narrower search shows the rest. */
const LIST_CAP = 300;

type Named = { id: string; name?: string; title?: string };

/**
 * KnowledgePage is the environment's knowledge graph as cards and a reader:
 * filter by kind, project and text, then follow a card's links. A card shows the
 * node's summary; bodies load one node at a time, so the page stays cheap
 * however long the notes are.
 */
export const KnowledgePage = memo(function KnowledgePage({
  rpc,
  projects,
  threads,
  onOpenThread,
}: {
  rpc: Rpc | null;
  projects: Named[];
  threads: Named[];
  onOpenThread: (threadId: string, projectId?: string) => void;
}) {
  const { graph, loading, error, refresh } = useKnowledgeGraph(rpc);
  const [notesOpen, setNotesOpen] = useState(false);
  const [query, setQuery] = useState("");
  const [kind, setKind] = useState<string | null>(null);
  const [project, setProject] = useState("");
  const [selected, setSelected] = useState<string | null>(null);

  const byId = useMemo(() => new Map(graph.nodes.map((n) => [n.id, n])), [graph.nodes]);
  const projectName = useMemo(() => new Map(projects.map((p) => [p.id, p.name ?? p.id])), [projects]);
  const threadTitle = useMemo(() => new Map(threads.map((t) => [t.id, t.title ?? t.id])), [threads]);

  const inProject = useMemo(
    () => (project ? graph.nodes.filter((n) => !n.projectId || n.projectId === project) : graph.nodes),
    [graph.nodes, project],
  );
  const counts = useMemo(() => {
    const c: Record<string, number> = {};
    for (const n of inProject) c[n.kind] = (c[n.kind] ?? 0) + 1;
    return c;
  }, [inProject]);
  const shown = useMemo(() => {
    const out: KnowledgeNode[] = [];
    for (let i = inProject.length - 1; i >= 0; i--) {
      const n = inProject[i];
      if ((kind === null || n.kind === kind) && matchesQuery(n, query)) out.push(n);
    }
    return out;
  }, [inProject, kind, query]);

  return (
    <div className="kg-page">
      <div className="kg-filters">
        <input
          className="kg-search"
          placeholder="Search cards"
          value={query}
          onChange={(e) => setQuery(e.target.value)}
        />
        <select className="kg-project" value={project} onChange={(e) => setProject(e.target.value)}>
          <option value="">All projects</option>
          {projects.map((p) => (
            <option key={p.id} value={p.id}>
              {p.name ?? p.id}
            </option>
          ))}
        </select>
        <div className="kg-kinds">
          <button className={kind === null ? "on" : ""} onClick={() => setKind(null)}>
            All <span>{inProject.length}</span>
          </button>
          {graph.kinds.map((k) => (
            <button key={k} className={kind === k ? "on" : ""} onClick={() => setKind(kind === k ? null : k)}>
              {k} <span>{counts[k] ?? 0}</span>
            </button>
          ))}
        </div>
        <button className="kg-refresh" onClick={refresh} disabled={loading}>
          Refresh
        </button>
        <button className="primary" onClick={() => setNotesOpen((o) => !o)} aria-expanded={notesOpen}>
          Meeting notes…
        </button>
      </div>
      {notesOpen && (
        <NotesForm
          rpc={rpc}
          projects={projects}
          onStarted={(threadId, projectId) => {
            setNotesOpen(false);
            onOpenThread(threadId, projectId);
          }}
        />
      )}
      {error && <div className="kg-error">{error}</div>}
      <div className="kg-body">
        <ul className="kg-cards">
          {shown.length === 0 && (
            <li className="kg-empty">
              {graph.nodes.length === 0
                ? "Nothing filed yet. Agents add requirements, findings, designs, plans and deliverables here as they work."
                : "No card matches."}
            </li>
          )}
          {shown.slice(0, LIST_CAP).map((n) => (
            <li key={n.id}>
              <button className={`kg-card${selected === n.id ? " on" : ""}`} onClick={() => setSelected(n.id)}>
                <span className="kg-card-head">
                  <span className={`kg-kind kg-kind-${n.kind}`}>{n.kind}</span>
                  <span className="kg-card-when">{new Date(n.at).toLocaleDateString()}</span>
                </span>
                <span className="kg-card-title">{n.title}</span>
                {n.summary && <span className="kg-card-summary">{n.summary}</span>}
                {(n.projectId || n.threadId) && (
                  <span className="kg-card-meta">
                    {n.projectId && <span>{projectName.get(n.projectId) ?? n.projectId}</span>}
                    {n.threadId && <span>{threadTitle.get(n.threadId) ?? n.threadId}</span>}
                  </span>
                )}
              </button>
            </li>
          ))}
          {shown.length > LIST_CAP && (
            <li className="kg-empty">{shown.length - LIST_CAP} more; narrow the search to see them.</li>
          )}
        </ul>
        <div className="kg-detail">
          {selected ? (
            <NodeReader
              rpc={rpc}
              id={selected}
              version={graph.edges.length}
              byId={byId}
              projectName={projectName}
              threadTitle={threadTitle}
              onSelect={setSelected}
              onOpenThread={onOpenThread}
            />
          ) : (
            <div className="kg-empty">Select a card to read it and follow its links.</div>
          )}
        </div>
      </div>
    </div>
  );
});

/**
 * NotesForm hands a meeting's minutes to a notes thread (notes.start): its lead
 * turns them into requirements, explores the projects they touch, and files
 * everything in the graph.
 */
function NotesForm({
  rpc,
  projects,
  onStarted,
}: {
  rpc: Rpc | null;
  projects: Named[];
  onStarted: (threadId: string, projectId: string) => void;
}) {
  const [title, setTitle] = useState("");
  const [projectId, setProjectId] = useState(projects[0]?.id ?? "");
  const [text, setText] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);

  const start = async () => {
    if (!rpc || !text.trim() || !projectId) return;
    setBusy(true);
    setError(null);
    try {
      const res = await rpc.call<{ threadId: string }>("notes.start", { projectId, title, text });
      onStarted(res.threadId, projectId);
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e));
    } finally {
      setBusy(false);
    }
  };

  return (
    <div className="kg-notes">
      <p className="kg-notes-help">
        Paste the minutes. A notes thread turns them into engineering requirements, sends agents to explore the
        projects they touch, and files the notes, requirements and findings here.
      </p>
      <div className="kg-notes-row">
        <input placeholder="Title (optional)" value={title} onChange={(e) => setTitle(e.target.value)} />
        <select value={projectId} onChange={(e) => setProjectId(e.target.value)} title="The project the notes thread runs in">
          {projects.map((p) => (
            <option key={p.id} value={p.id}>
              {p.name ?? p.id}
            </option>
          ))}
        </select>
      </div>
      <textarea
        rows={10}
        placeholder="Meeting notes"
        value={text}
        onChange={(e) => setText(e.target.value)}
      />
      {projects.length === 0 && <div className="kg-error">Add a project first: the notes thread runs in one.</div>}
      {error && <div className="kg-error">{error}</div>}
      <div className="kg-notes-row">
        <button className="primary" onClick={start} disabled={busy || !text.trim() || !projectId}>
          {busy ? "Starting…" : "Turn into requirements"}
        </button>
      </div>
    </div>
  );
}

/** One node's body and links, loaded on select and again when links change. */
function NodeReader({
  rpc,
  id,
  version,
  byId,
  projectName,
  threadTitle,
  onSelect,
  onOpenThread,
}: {
  rpc: Rpc | null;
  id: string;
  version: number;
  byId: Map<string, KnowledgeNode>;
  projectName: Map<string, string>;
  threadTitle: Map<string, string>;
  onSelect: (id: string) => void;
  onOpenThread: (threadId: string) => void;
}) {
  const [view, setView] = useState<{ node: KnowledgeNode; edges: KnowledgeEdge[] | null } | null>(null);
  const [error, setError] = useState<string | null>(null);

  useEffect(() => {
    if (!rpc) return;
    let live = true;
    rpc
      .call<{ node: KnowledgeNode; edges: KnowledgeEdge[] | null }>("knowledge.node", { id })
      .then((v) => {
        if (!live) return;
        setView(v);
        setError(null);
      })
      .catch((e: unknown) => live && setError(e instanceof Error ? e.message : String(e)));
    return () => {
      live = false;
    };
  }, [rpc, id, version]);

  if (error) return <div className="kg-error">{error}</div>;
  if (!view || view.node.id !== id) return <div className="kg-empty">Loading…</div>;
  const { node } = view;
  const edges = view.edges ?? [];
  const link = (other: string, label: string, key: string) => (
    <li key={key}>
      <span className="kg-rel">{label}</span>
      <button className="kg-link" onClick={() => onSelect(other)}>
        {byId.get(other)?.title ?? other}
      </button>
    </li>
  );

  return (
    <article className="kg-reader">
      <header>
        <span className={`kg-kind kg-kind-${node.kind}`}>{node.kind}</span>
        <h3>{node.title}</h3>
        <div className="kg-meta">
          {node.projectId && <span>{projectName.get(node.projectId) ?? node.projectId}</span>}
          {node.threadId && (
            <button className="kg-link" onClick={() => onOpenThread(node.threadId!)}>
              {threadTitle.get(node.threadId) ?? node.threadId}
            </button>
          )}
          {node.author && <span>{node.author}</span>}
          <span>{new Date(node.at).toLocaleString()}</span>
          <span className="kg-id">{node.id}</span>
        </div>
      </header>
      {node.body && (
        <div className="kg-text">
          <Markdown text={node.body} />
        </div>
      )}
      {edges.length > 0 && (
        <ul className="kg-links">
          {edges.map((e, i) =>
            e.from === node.id
              ? link(e.to, e.rel.replace(/_/g, " "), `o${i}`)
              : link(e.from, `← ${e.rel.replace(/_/g, " ")}`, `i${i}`),
          )}
        </ul>
      )}
    </article>
  );
}
