import { useEffect, useMemo, useRef, useState } from "react";
import type { Rpc } from "../lib/rpc";
import { onWorkflowChange } from "../lib/workflowChanges";
import {
  KIND_LABEL,
  artifactsForNode,
  changeTotals,
  isUnsupportedMethod,
  makeSingleFlight,
  receiversOf,
  runtimeLabel,
  scopeKey,
  scopeParams,
  shortHash,
  sortScopeNewestFirst,
  verifyState,
  type Artifact,
  type ArtifactDetail,
  type ArtifactExport,
  type ArtifactListing,
  type ArtifactScope,
  type SingleFlight,
} from "../lib/artifacts";
import { ArtifactHtmlFrame } from "./FluidFrame";
import { Markdown } from "./Markdown";

type ListState = { key: string; listing?: ArtifactListing; error?: string; unsupported?: boolean };

/** How many changed files a row lists before "and N more". */
const FILES_SHOWN = 5;

/**
 * useArtifactListing reads artifact.list for a scope. One read is in flight at a
 * time, with one trailing read for anything that changed meanwhile. A reply for a
 * previous scope is dropped: its state is tagged with the scope key, and the
 * effect's cleanup stops it from setting state at all.
 */
function useArtifactListing(rpc: Rpc | null, scope: ArtifactScope, reloadKey: unknown): ListState | null {
  const key = scopeKey(scope);
  const [state, setState] = useState<ListState | null>(null);
  const flight = useRef<SingleFlight | null>(null);
  const seen = useRef(reloadKey);

  useEffect(() => {
    if (!rpc) return;
    let live = true;
    const f = makeSingleFlight(async () => {
      try {
        const listing = await rpc.call<ArtifactListing>("artifact.list", scopeParams(scope));
        if (live) setState({ key, listing });
      } catch (e) {
        const message = e instanceof Error ? e.message : String(e);
        if (live) setState({ key, error: message, unsupported: isUnsupportedMethod(message) });
      }
    });
    flight.current = f;
    f.request();
    // A run list follows workflow.changed for its own run. A thread list follows
    // it when the thread's ledger is that run's, which is true for a workflow
    // stage thread; a pipeline ledger is named by its thread id, so it never matches.
    const off = "runId" in scope ? onWorkflowChange(rpc, scope.runId, () => f.request()) : () => undefined;
    return () => {
      live = false;
      off();
      f.cancel();
      flight.current = null;
    };
    // The key stands for the scope: a new object with the same key is the same selection.
  }, [rpc, key]);

  const ledger = state?.key === key ? state.listing?.ledger : undefined;
  const threadScope = key.startsWith("thread:");
  useEffect(() => {
    if (!rpc || !threadScope || !ledger) return;
    return onWorkflowChange(rpc, ledger, () => flight.current?.request());
  }, [rpc, key, threadScope, ledger]);

  // A caller's reloadKey change (a turn ended) refetches. The mount is not a change.
  useEffect(() => {
    if (seen.current === reloadKey) return;
    seen.current = reloadKey;
    flight.current?.request();
  }, [reloadKey]);

  return state?.key === key ? state : null;
}

export type ArtifactListProps = {
  rpc: Rpc | null;
  scope: ArtifactScope;
  /** Show only this workflow node's artifacts. Undefined shows the whole scope, with its verify badge. */
  node?: string;
  /** Refetch when this value changes, e.g. when a thread's turn ends. */
  reloadKey?: unknown;
  onOpenThread?: (threadId: string) => void;
  onOpenAgent?: (agentId: string) => void;
};

/**
 * ArtifactList is a run's, a thread's, or one subagent's artifacts, newest revision
 * first. Each row names what it was made from, who was sent it, its thread and
 * subagent, its verdict and its changed files. Opening one (or the audit) shows it
 * as Markdown or HTML, and can save either file. Older daemons without artifact.list
 * show nothing. Callers mount it only while it is visible: it fetches on mount.
 */
export function ArtifactList({ rpc, scope, node, reloadKey, onOpenThread, onOpenAgent }: ArtifactListProps) {
  const key = scopeKey(scope);
  const state = useArtifactListing(rpc, scope, reloadKey);
  // null: nothing open. id null: the whole audit.
  const [open, setOpen] = useState<{ id: string | null } | null>(null);
  // Switching run or thread starts with nothing open; otherwise the viewer
  // would keep showing the previous scope's record while pointing at the new ledger.
  useEffect(() => {
    setOpen(null);
  }, [key]);

  if (!rpc) return null;
  if (state === null) return <p className="hint">Loading artifacts…</p>;
  if (state.unsupported) return null;
  if (state.error !== undefined) return <p className="hint artifact-error">{state.error}</p>;
  if (state.listing === undefined) return <p className="hint">Loading artifacts…</p>;
  return (
    <ArtifactListView
      key={key}
      scopeKey={key}
      rpc={rpc}
      listing={state.listing}
      node={node}
      open={open}
      onOpen={setOpen}
      onOpenThread={onOpenThread}
      onOpenAgent={onOpenAgent}
    />
  );
}

function ArtifactListView({
  scopeKey,
  rpc,
  listing,
  node,
  open,
  onOpen,
  onOpenThread,
  onOpenAgent,
}: {
  scopeKey: string;
  rpc: Rpc;
  listing: ArtifactListing;
  node?: string;
  open: { id: string | null } | null;
  onOpen: (v: { id: string | null } | null) => void;
  onOpenThread?: (threadId: string) => void;
  onOpenAgent?: (agentId: string) => void;
}) {
  const byId = useMemo(() => new Map(listing.artifacts.map((a) => [a.id, a])), [listing.artifacts]);
  const receivers = useMemo(() => receiversOf(listing.deliveries), [listing.deliveries]);
  const rows = node === undefined ? sortScopeNewestFirst(listing.artifacts) : artifactsForNode(listing.artifacts, node);
  const verdict = verifyState(listing.verify);

  return (
    <section className="artifacts" aria-label="Artifacts">
      <div className="artifacts-head">
        {node === undefined && (
          <div
            className={`artifact-verify ${verdict.tone}`}
            role="status"
            title={`${listing.verify.records} records · head ${shortHash(listing.verify.head)}`}
          >
            <strong>{verdict.label}</strong>
            {verdict.problem && <span>{verdict.problem}</span>}
            {verdict.warning && <span className="artifact-note">{verdict.warning}</span>}
          </div>
        )}
        <button type="button" className="ghost sm" onClick={() => onOpen({ id: null })}>
          Audit
        </button>
      </div>
      {open && (
        <ArtifactViewer
          key={`${scopeKey}:${listing.ledger}:${open.id ?? "audit"}`}
          rpc={rpc}
          ledger={listing.ledger}
          id={open.id}
          onClose={() => onOpen(null)}
        />
      )}
      {rows.length === 0 ? (
        <p className="hint">No artifacts yet.</p>
      ) : (
        <ol className="artifact-rows">
          {rows.map((a) => (
            <ArtifactRow
              key={a.id}
              artifact={a}
              byId={byId}
              receivers={receivers.get(a.id) ?? []}
              onOpen={(id) => onOpen({ id })}
              onOpenThread={onOpenThread}
              onOpenAgent={onOpenAgent}
            />
          ))}
        </ol>
      )}
    </section>
  );
}

function ArtifactRow({
  artifact: a,
  byId,
  receivers,
  onOpen,
  onOpenThread,
  onOpenAgent,
}: {
  artifact: Artifact;
  byId: Map<string, Artifact>;
  receivers: string[];
  onOpen: (id: string) => void;
  onOpenThread?: (threadId: string) => void;
  onOpenAgent?: (agentId: string) => void;
}) {
  const runtime = runtimeLabel(a.runtimes);
  const totals = changeTotals(a.changes);
  const files = a.changes?.files ?? [];
  return (
    <li className="artifact-row">
      <div className="artifact-line">
        <span className="artifact-kind">{KIND_LABEL[a.kind]}</span>
        <button type="button" className="artifact-title" title={a.title} onClick={() => onOpen(a.id)}>
          {a.title}
        </button>
        <span className="hint">r{a.revision}</span>
        <code className="artifact-hash" title={a.hash}>
          {shortHash(a.hash)}
        </code>
      </div>
      <div className="artifact-meta hint">
        <span>{a.author}</span>
        <time dateTime={a.createdAt}>{new Date(a.createdAt).toLocaleString()}</time>
        {runtime && <span>{runtime}</span>}
        {a.verdict && <span>Verdict: {a.verdict}</span>}
        {a.failed && <span className="artifact-failed">Failed</span>}
      </div>
      <div className="artifact-links">
        <span className="hint">Thread</span>
        {onOpenThread ? (
          <button type="button" className="ghost sm artifact-id" title={a.threadId} onClick={() => onOpenThread(a.threadId)}>
            {a.threadId}
          </button>
        ) : (
          <code className="hint artifact-id" title={a.threadId}>
            {a.threadId}
          </code>
        )}
        {a.agentId && (
          <>
            <span className="hint">Agent</span>
            {onOpenAgent ? (
              <button type="button" className="ghost sm" title={a.agentId} onClick={() => onOpenAgent(a.agentId!)}>
                {a.role || a.agentId}
              </button>
            ) : (
              <code className="hint artifact-id" title={a.agentId}>
                {a.role || a.agentId}
              </code>
            )}
          </>
        )}
      </div>
      {(a.inputs?.length ?? 0) > 0 && (
        <div className="artifact-links">
          <span className="hint">From</span>
          {a.inputs?.map((id) => {
            const input = byId.get(id);
            return input ? (
              <button key={id} type="button" className="ghost sm" title={input.title} onClick={() => onOpen(id)}>
                {input.title}
              </button>
            ) : (
              <code key={id} className="hint artifact-id" title="Not in this ledger">
                {id}
              </code>
            );
          })}
        </div>
      )}
      {receivers.length > 0 && (
        <div className="artifact-links">
          <span className="hint">Received by</span>
          {receivers.map((t) =>
            onOpenThread ? (
              <button key={t} type="button" className="ghost sm artifact-id" title={t} onClick={() => onOpenThread(t)}>
                {t}
              </button>
            ) : (
              <code key={t} className="hint artifact-id" title={t}>
                {t}
              </code>
            ),
          )}
        </div>
      )}
      {a.changes && (
        <div className="artifact-files">
          <span className="hint">
            {totals.files} {totals.files === 1 ? "file" : "files"} · <span className="artifact-add">+{totals.added}</span>{" "}
            <span className="artifact-del">−{totals.removed}</span>
            {a.changes.patchTruncated ? " · patch truncated" : ""}
          </span>
          <ul>
            {files.slice(0, FILES_SHOWN).map((f) => (
              <li key={f.path}>
                <code>{f.path}</code> <span className="artifact-add">+{f.added}</span>{" "}
                <span className="artifact-del">−{f.removed}</span>
              </li>
            ))}
            {files.length > FILES_SHOWN && <li className="hint">and {files.length - FILES_SHOWN} more</li>}
          </ul>
        </div>
      )}
    </li>
  );
}

type Format = "md" | "html";

/**
 * ArtifactViewer shows one artifact, or the whole audit, as Markdown or HTML. It
 * is keyed by the artifact it shows, so a viewer never holds another's documents,
 * and it stops setting state once closed. The record loads on open; each document
 * loads when first shown or saved.
 */
function ArtifactViewer({
  rpc,
  ledger,
  id,
  onClose,
}: {
  rpc: Rpc;
  ledger: string;
  id: string | null;
  onClose: () => void;
}) {
  const [detail, setDetail] = useState<ArtifactDetail | null>(null);
  const [docs, setDocs] = useState<Partial<Record<Format, ArtifactExport>>>({});
  const [tab, setTab] = useState<Format>("md");
  const [error, setError] = useState<string | null>(null);
  const [saving, setSaving] = useState(false);
  const alive = useRef(false);
  useEffect(() => {
    alive.current = true;
    return () => {
      alive.current = false;
    };
  }, []);

  const message = (e: unknown) => (e instanceof Error ? e.message : String(e));

  // The record and, for the audit, its Markdown: loaded once per scope and id.
  useEffect(() => {
    let live = true;
    setDetail(null);
    setDocs({});
    setError(null);
    if (id !== null) {
      rpc
        .call<ArtifactDetail>("artifact.get", { ledger, id })
        .then((d) => live && setDetail(d))
        .catch((e) => live && setError(message(e)));
    } else {
      void ensure("md").catch((e) => live && setError(message(e)));
    }
    return () => {
      live = false;
    };
    // A scope change remounts the viewer through its key as well.
  }, [rpc, ledger, id]);

  // Fetches a document unless it is already here. The reply lands only while mounted.
  const ensure = async (format: Format): Promise<ArtifactExport> => {
    const have = docs[format];
    if (have) return have;
    const doc = await rpc.call<ArtifactExport>("artifact.export", {
      ledger,
      format,
      ...(id !== null ? { id } : {}),
    });
    if (alive.current) setDocs((d) => ({ ...d, [format]: doc }));
    return doc;
  };

  useEffect(() => {
    if (tab !== "html") return;
    // ensure reads the docs of this render: a shown HTML tab loads once.
    void ensure("html").catch((e) => alive.current && setError(message(e)));
  }, [tab]);

  const save = async (format: Format) => {
    setSaving(true);
    setError(null);
    try {
      const doc = await ensure(format);
      const { saveTextFile } = await import("../lib/saveFile");
      await saveTextFile(doc.name, doc.content, format === "md" ? "text/markdown" : "text/html");
    } catch (e) {
      if (alive.current) setError(message(e));
    } finally {
      if (alive.current) setSaving(false);
    }
  };

  const markdown = id === null ? docs.md?.content : detail?.body;
  const patch = detail?.changes?.patch;
  return (
    <div className="artifact-viewer" role="region" aria-label={id === null ? "Audit" : "Artifact"}>
      <header>
        <strong>{id === null ? "Audit" : (detail?.title ?? "Artifact")}</strong>
        <button type="button" className={`ghost sm${tab === "md" ? " on" : ""}`} aria-pressed={tab === "md"} onClick={() => setTab("md")}>
          Markdown
        </button>
        <button type="button" className={`ghost sm${tab === "html" ? " on" : ""}`} aria-pressed={tab === "html"} onClick={() => setTab("html")}>
          HTML
        </button>
        <button type="button" className="ghost sm" disabled={saving} onClick={() => void save("md")}>
          Save Markdown
        </button>
        <button type="button" className="ghost sm" disabled={saving} onClick={() => void save("html")}>
          Save HTML
        </button>
        <button type="button" className="ghost sm" onClick={onClose}>
          Close
        </button>
      </header>
      {error && <p className="hint artifact-error">{error}</p>}
      {detail && (
        <dl className="artifact-facts">
          <dt>Hash</dt>
          <dd>{detail.hash}</dd>
          <dt>Prev</dt>
          <dd>{detail.prevHash || "genesis"}</dd>
          <dt>Node</dt>
          <dd>{detail.node}</dd>
          <dt>Thread</dt>
          <dd>{detail.threadId}</dd>
          <dt>Seq</dt>
          <dd>{detail.seq}</dd>
          {detail.bodyTruncated && (
            <>
              <dt>Body</dt>
              <dd>Truncated in the ledger ({detail.bodyBytes} bytes)</dd>
            </>
          )}
        </dl>
      )}
      {tab === "md" ? (
        <div className="artifact-body">
          {markdown === undefined ? <p className="hint">Loading…</p> : <Markdown text={markdown} />}
          {patch && (
            <details>
              <summary className="hint">Patch</summary>
              <pre className="artifact-patch">{patch}</pre>
            </details>
          )}
        </div>
      ) : (
        <div className="artifact-html">
          {docs.html ? <ArtifactHtmlFrame html={docs.html.content} /> : <p className="hint">Loading…</p>}
        </div>
      )}
    </div>
  );
}
