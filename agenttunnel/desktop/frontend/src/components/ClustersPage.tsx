import {
  memo,
  useCallback,
  useEffect,
  useMemo,
  useRef,
  useState,
  type FormEvent,
  type KeyboardEvent as ReactKeyboardEvent,
} from "react";
import type { Rpc } from "../lib/rpc";
import { useEscapeClose } from "../lib/escape";
import { tabProps } from "../lib/tabProps";
import {
  attentionWorkloadCount,
  attentionWorkloads,
  clusterHealth,
  clusterLabelPairs,
  clusterMatchesQuery,
  filterResourceRows,
  fleetSummary,
  formatAge,
  formatLabels,
  issueTone,
  resourceKindInfo,
  RESOURCE_GROUPS,
  RESOURCE_KINDS,
  workloadStatusCounts,
  workloadTone,
  type ClusterInfo,
  type ClusterOverview,
  type ContextView,
  type InventoryView,
  type LogView,
  type NodeDetail,
  type ObjectView,
  type PodIssue,
  type PodStats,
  type ResourceList,
  type ResourceRow,
  type TeleportStatus,
  type Tone,
  type WorkloadSummary,
} from "../lib/clusters";
import { ModalSheet } from "./ModalSheet";

type ThreadOption = { id: string; title: string; projectId?: string; general?: boolean };
type ContextRequest = { cluster: string; namespace?: string; resource?: string; name?: string };
type Notice = { tone: "ok" | "err"; text: string };

type ClustersPageProps = {
  rpc: Rpc | null;
  threads: ThreadOption[];
  onStartThread: (prompt: string) => void | Promise<void>;
  onNewThreadDraft: (text: string) => void | Promise<void>;
  onAttachContext: (threadId: string, text: string) => void | Promise<void>;
};

const OVERVIEW_AT_ONCE = 3;
const OVERVIEW_ROWS_CAP = 25;
const OVERVIEW_ATTENTION_CAP = 8;
const NAMESPACE_ROWS_CAP = 30;
const PICKER_ROWS_CAP = 80;

function hostOf(server?: string): string {
  return (server ?? "").replace(/^https?:\/\//, "");
}

function rowProps(onActivate: () => void) {
  return {
    tabIndex: 0,
    onClick: onActivate,
    onKeyDown: (e: ReactKeyboardEvent<HTMLTableRowElement>) => {
      if (e.key === "Enter" || e.key === " ") {
        e.preventDefault();
        onActivate();
      }
    },
  };
}

function workloadResource(kind: string): string {
  switch (kind) {
    case "Deployment":
      return "deployments";
    case "StatefulSet":
      return "statefulsets";
    case "DaemonSet":
      return "daemonsets";
    case "Job":
      return "jobs";
    default:
      return "deployments";
  }
}

function nodeRowOf(n: NodeDetail): ResourceRow {
  const status = n.ready ? (n.unschedulable ? "Ready (cordoned)" : "Ready") : "NotReady";
  const detail = [n.cpu ? `${n.cpu} CPU` : "", n.memory ?? "", n.version ?? "", n.ip ?? ""].filter(Boolean).join(" · ");
  return {
    kind: "Node",
    name: n.name,
    status,
    detail,
    tone: !n.ready ? "err" : n.unschedulable ? "warn" : "ok",
    createdAt: n.createdAt,
  };
}

function workloadRowOf(w: WorkloadSummary): ResourceRow {
  return {
    kind: w.kind,
    name: w.name,
    namespace: w.namespace,
    status: `${w.ready}/${w.desired} ready`,
    detail: w.status,
    tone: workloadTone(w.status),
    createdAt: w.createdAt,
  };
}

function podIssueRowOf(p: PodIssue): ResourceRow {
  const detail = [p.phase, p.restarts > 0 ? `${p.restarts} restarts` : "", p.node ? `node ${p.node}` : ""].filter(Boolean).join(" · ");
  return {
    kind: "Pod",
    name: p.name,
    namespace: p.namespace,
    status: p.reason || p.phase,
    detail,
    tone: issueTone(p.reason || p.phase),
  };
}

function ToneDot({ tone }: { tone: string }) {
  return <span className={`k8s-dot ${tone}`} aria-hidden="true" />;
}

function PodBar({ pods }: { pods: PodStats }) {
  if (pods.total <= 0) return null;
  const segments = [
    { key: "running", n: pods.running, cls: "ok" },
    { key: "pending", n: pods.pending, cls: "warn" },
    { key: "failed", n: pods.failed, cls: "err" },
    { key: "succeeded", n: pods.succeeded, cls: "neutral" },
    { key: "unknown", n: pods.unknown, cls: "neutral" },
  ].filter((s) => s.n > 0);
  return (
    <div
      className="k8s-podbar"
      role="img"
      aria-label={`Pods: ${pods.running} running, ${pods.pending} pending, ${pods.failed} failed, ${pods.succeeded} succeeded`}
    >
      {segments.map((s) => (
        <span key={s.key} className={s.cls} style={{ flexGrow: s.n }} title={`${s.n} ${s.key}`} />
      ))}
    </div>
  );
}

function TeleportBadge({ teleport }: { teleport?: TeleportStatus }) {
  if (!teleport) {
    return (
      <span className="k8s-tp">
        <span className="k8s-tp-badge">Teleport</span>
        <span className="k8s-tp-user">checking…</span>
      </span>
    );
  }
  if (!teleport.available) {
    return (
      <span className="k8s-tp" title={teleport.message}>
        <span className="k8s-tp-badge err">Teleport</span>
        <span className="k8s-tp-user">tsh not found</span>
      </span>
    );
  }
  if (!teleport.loggedIn) {
    return (
      <span className="k8s-tp" title={teleport.message}>
        <span className="k8s-tp-badge warn">Teleport</span>
        <span className="k8s-tp-user">not logged in</span>
      </span>
    );
  }
  return (
    <span className="k8s-tp">
      <span className="k8s-tp-badge ok">Teleport</span>
      <span className="k8s-tp-user">
        {teleport.user || "user"}@{teleport.proxy || "proxy"}
      </span>
      {teleport.cluster && <span className="k8s-tp-cluster">{teleport.cluster}</span>}
      <span
        className={`k8s-tp-synced${teleport.syncedAt ? "" : " warn"}`}
        title={teleport.syncedAt ? new Date(teleport.syncedAt).toLocaleString() : "Run Sync Teleport"}
      >
        {teleport.syncedAt ? "kubeconfig synced" : "kubeconfig not synced"}
      </span>
    </span>
  );
}

function StatTile({
  label,
  value,
  sub,
  tone = "",
  onClick,
}: {
  label: string;
  value: string;
  sub?: string;
  tone?: Tone;
  onClick?: () => void;
}) {
  const body = (
    <>
      <span className="k8s-stat-label">{label}</span>
      <span className={`k8s-stat-value${tone ? ` ${tone}` : ""}`}>{value}</span>
      {sub && <span className="k8s-stat-sub">{sub}</span>}
    </>
  );
  return onClick ? (
    <button className="k8s-stat" onClick={onClick}>
      {body}
    </button>
  ) : (
    <div className="k8s-stat">{body}</div>
  );
}

function ClusterCard({
  cluster,
  overview,
  loading,
  error,
  health,
  onOpen,
}: {
  cluster: ClusterInfo;
  overview?: ClusterOverview;
  loading: boolean;
  error?: string;
  health: ReturnType<typeof clusterHealth>;
  onOpen: (name: string) => void;
}) {
  const labels = clusterLabelPairs(cluster.labels);
  const problemCount = overview ? (overview.problemsTotal ?? overview.problems.length) : 0;
  const counts = overview ? workloadStatusCounts(overview) : undefined;
  const active = counts ? (counts.degraded ?? 0) + (counts.failed ?? 0) : 0;
  return (
    <article
      className="k8s-card"
      role="button"
      tabIndex={0}
      aria-label={`Open cluster ${cluster.name}${labels.length ? ` (${formatLabels(cluster.labels)})` : ""}`}
      onClick={() => onOpen(cluster.name)}
      onKeyDown={(e) => {
        if (e.key === "Enter" || e.key === " ") {
          e.preventDefault();
          onOpen(cluster.name);
        }
      }}
    >
      <header className="k8s-card-head">
        <div className="k8s-card-title">
          <ToneDot tone={health.tone} />
          <h3 className="k8s-card-name">{cluster.name}</h3>
          {cluster.source === "teleport" && <span className="k8s-chip accent">Teleport</span>}
          {cluster.current && <span className="k8s-chip">current</span>}
          {!cluster.accessible && <span className="k8s-chip warn">no access</span>}
        </div>
        <span className={`k8s-tone ${health.tone}`}>{health.label}</span>
      </header>
      <p className="k8s-card-meta">
        {cluster.source === "teleport"
          ? [cluster.teleportCluster && `cluster ${cluster.teleportCluster}`, cluster.proxy && `via ${cluster.proxy}`]
              .filter(Boolean)
              .join(" · ") || "Teleport"
          : cluster.context
            ? `context ${cluster.context}`
            : "kubeconfig"}
        {cluster.server && (
          <>
            {" · "}
            <span className="k8s-mono">{hostOf(cluster.server)}</span>
          </>
        )}
      </p>
      {labels.length > 0 && (
        <div className="k8s-chips" title={formatLabels(cluster.labels)}>
          {labels.map((b) => (
            <span key={b.key} className="k8s-chip">
              {b.key}={b.value}
            </span>
          ))}
        </div>
      )}
      {!cluster.accessible ? (
        <p className="k8s-card-msg warn">{cluster.hint || "No kubeconfig context for this cluster."}</p>
      ) : error ? (
        <p className="k8s-card-msg err">{error}</p>
      ) : !overview ? (
        <p className="k8s-card-msg dim">{loading ? "Reading cluster…" : "No health data yet."}</p>
      ) : (
        <>
          <div className="k8s-card-stats">
            <div className="k8s-mini-stat">
              <span className={`k8s-mini-value${overview.nodes.notReady > 0 ? " err" : ""}`}>
                {overview.nodes.ready}/{overview.nodes.total}
              </span>
              <span className="k8s-mini-label">nodes ready</span>
            </div>
            <div className="k8s-mini-stat">
              <span className={`k8s-mini-value${overview.pods.failed > 0 ? " err" : ""}`}>
                {overview.pods.running}/{overview.pods.total}
              </span>
              <span className="k8s-mini-label">pods running</span>
            </div>
            <div className="k8s-mini-stat">
              <span className="k8s-mini-value">{overview.workloadsTotal ?? overview.workloads.length}</span>
              <span className="k8s-mini-label">workloads</span>
            </div>
            <div className="k8s-mini-stat">
              <span className={`k8s-mini-value${problemCount > 0 ? " err" : ""}`}>{problemCount}</span>
              <span className="k8s-mini-label">unhealthy pods</span>
            </div>
            <div className="k8s-mini-stat">
              <span className={`k8s-mini-value${overview.warnings.length > 0 ? " warn" : ""}`}>{overview.warnings.length}</span>
              <span className="k8s-mini-label">warnings</span>
            </div>
            <div className="k8s-mini-stat">
              <span className={`k8s-mini-value${active > 0 ? " err" : ""}`}>{active}</span>
              <span className="k8s-mini-label">degraded wklds</span>
            </div>
          </div>
          <PodBar pods={overview.pods} />
          {overview.errors && Object.keys(overview.errors).length > 0 && (
            <p className="k8s-card-msg warn">
              Partial data: {Object.entries(overview.errors).map(([k, v]) => `${k}: ${v}`).join(" · ")}
            </p>
          )}
        </>
      )}
      <footer className="k8s-card-foot">
        <span className="k8s-card-hint">
          {cluster.scope ? `scope ${cluster.scope}` : cluster.namespace ? `namespace ${cluster.namespace}` : ""}
        </span>
        <span className="k8s-card-open">Open →</span>
      </footer>
    </article>
  );
}

// Keep this file's helpers pure and deterministic for the bun tests.

function AllClusters({
  clusters,
  summary,
  overviews,
  overviewLoading,
  overviewErrors,
  onOpen,
}: {
  clusters: ClusterInfo[];
  summary: ReturnType<typeof fleetSummary>;
  overviews: Record<string, ClusterOverview>;
  overviewLoading: Record<string, boolean>;
  overviewErrors: Record<string, string>;
  onOpen: (name: string) => void;
}) {
  return (
    <div className="k8s-overview">
      <div className="k8s-fleet">
        <div className="k8s-fleet-stat">
          <span className="k8s-fleet-value">
            {summary.accessible}
            <small>/{summary.clusters}</small>
          </span>
          <span className="k8s-fleet-label">clusters with access</span>
        </div>
        <div className="k8s-fleet-stat">
          <span className="k8s-fleet-value">
            {summary.nodesReady}
            <small>/{summary.nodes}</small>
          </span>
          <span className="k8s-fleet-label">nodes ready</span>
        </div>
        <div className="k8s-fleet-stat">
          <span className="k8s-fleet-value">
            {summary.podsRunning}
            <small>/{summary.pods}</small>
          </span>
          <span className="k8s-fleet-label">pods running</span>
        </div>
        <div className={`k8s-fleet-stat${summary.problems > 0 ? " err" : ""}`}>
          <span className="k8s-fleet-value">{summary.problems}</span>
          <span className="k8s-fleet-label">unhealthy pods</span>
        </div>
        <div className={`k8s-fleet-stat${summary.warnings > 0 ? " warn" : ""}`}>
          <span className="k8s-fleet-value">{summary.warnings}</span>
          <span className="k8s-fleet-label">warning events</span>
        </div>
        <div className={`k8s-fleet-stat${summary.degradedWorkloads > 0 ? " err" : ""}`}>
          <span className="k8s-fleet-value">{summary.degradedWorkloads}</span>
          <span className="k8s-fleet-label">degraded workloads</span>
        </div>
        <div className="k8s-fleet-source">
          <span className="k8s-chip accent">Teleport {summary.teleport}</span>
          <span className="k8s-chip">kubeconfig {summary.kubeconfig}</span>
        </div>
      </div>
      {clusters.length === 0 ? (
        <div className="k8s-empty">No clusters match your filter.</div>
      ) : (
        <div className="k8s-cards">
          {clusters.map((c) => (
            <ClusterCard
              key={c.name}
              cluster={c}
              overview={overviews[c.name]}
              loading={!!overviewLoading[c.name]}
              error={overviewErrors[c.name]}
              health={clusterHealth(overviews[c.name], overviewErrors[c.name])}
              onOpen={onOpen}
            />
          ))}
        </div>
      )}
    </div>
  );
}

type ClusterDetailProps = {
  rpc: Rpc | null;
  cluster: ClusterInfo;
  overview?: ClusterOverview;
  loading: boolean;
  error?: string;
  syncing: boolean;
  onRefresh: () => void;
  onSync: () => void;
  onAsk: (req: ContextRequest, question: string) => Promise<void>;
  onSendContext: (req: ContextRequest) => Promise<void>;
};

function ClusterDetail({
  rpc,
  cluster,
  overview,
  loading,
  error,
  syncing,
  onRefresh,
  onSync,
  onAsk,
  onSendContext,
}: ClusterDetailProps) {
  const [tab, setTab] = useState<"overview" | "resources">("overview");
  const [resourceKind, setResourceKind] = useState("pods");
  const [customOpen, setCustomOpen] = useState(false);
  const [customValue, setCustomValue] = useState("");
  const [namespace, setNamespace] = useState("");
  const [resourceQuery, setResourceQuery] = useState("");
  const [resources, setResources] = useState<ResourceList | null>(null);
  const [resourcesLoading, setResourcesLoading] = useState(false);
  const [resourcesError, setResourcesError] = useState<string | null>(null);
  const [resourcesReload, setResourcesReload] = useState(0);
  const [selectedRow, setSelectedRow] = useState<ResourceRow | null>(null);
  const [objectView, setObjectView] = useState<ObjectView | null>(null);
  const [objectLoading, setObjectLoading] = useState(false);
  const [objectError, setObjectError] = useState<string | null>(null);
  const [logs, setLogs] = useState<LogView | null>(null);
  const [logsLoading, setLogsLoading] = useState(false);
  const [logsError, setLogsError] = useState<string | null>(null);
  const [logContainer, setLogContainer] = useState("");
  const [ask, setAsk] = useState("");
  const [busy, setBusy] = useState<string | null>(null);

  const kind = useMemo(() => resourceKindInfo(resourceKind), [resourceKind]);
  const namespaced = kind.namespaced;
  const effectiveNamespace = namespaced ? namespace : "";

  useEffect(() => {
    if (!rpc || !cluster.accessible || tab !== "resources") return;
    let live = true;
    setResourcesLoading(true);
    setResourcesError(null);
    rpc
      .call<ResourceList>("cluster.resources", {
        cluster: cluster.name,
        resource: resourceKind,
        namespace: effectiveNamespace,
        allNamespaces: namespaced && effectiveNamespace === "",
      })
      .then((res) => {
        if (live) setResources(res);
      })
      .catch((e) => {
        if (!live) return;
        setResources(null);
        setResourcesError(e instanceof Error ? e.message : String(e));
      })
      .finally(() => {
        if (live) setResourcesLoading(false);
      });
    return () => {
      live = false;
    };
  }, [rpc, cluster.accessible, cluster.name, tab, resourceKind, effectiveNamespace, namespaced, resourcesReload]);

  useEffect(() => {
    if (!rpc || !cluster.accessible || !selectedRow) {
      setObjectView(null);
      setObjectError(null);
      setLogs(null);
      setLogsError(null);
      return;
    }
    let live = true;
    setObjectLoading(true);
    setObjectError(null);
    setObjectView(null);
    setLogs(null);
    setLogsError(null);
    setLogContainer("");
    rpc
      .call<ObjectView>("cluster.resource", {
        cluster: cluster.name,
        resource: resourceKind,
        name: selectedRow.name,
        namespace: selectedRow.namespace ?? "",
      })
      .then((obj) => {
        if (live) setObjectView(obj);
      })
      .catch((e) => {
        if (live) setObjectError(e instanceof Error ? e.message : String(e));
      })
      .finally(() => {
        if (live) setObjectLoading(false);
      });
    return () => {
      live = false;
    };
  }, [rpc, cluster.accessible, cluster.name, resourceKind, selectedRow]);

  const namespaceChoices = useMemo(() => {
    const names = new Set((overview?.namespaces ?? []).map((n) => n.name));
    if (namespace) names.add(namespace);
    return Array.from(names).sort();
  }, [overview?.namespaces, namespace]);

  const visibleRows = useMemo(
    () => filterResourceRows(resources?.rows ?? [], resourceQuery),
    [resources, resourceQuery],
  );

  const runAction = async (key: string, fn: () => Promise<void>) => {
    if (busy) return;
    setBusy(key);
    try {
      await fn();
    } finally {
      setBusy(null);
    }
  };

  const submitAsk = (e: FormEvent) => {
    e.preventDefault();
    void runAction("ask", async () => {
      await onAsk({ cluster: cluster.name }, ask);
      setAsk("");
    });
  };

  const openResource = (nextKind: string, nextNamespace = "") => {
    setTab("resources");
    setCustomOpen(false);
    setResourceKind(nextKind);
    setNamespace(nextNamespace);
    setResourceQuery("");
    setSelectedRow(null);
  };

  const inspectRow = (nextKind: string, row: ResourceRow) => {
    setTab("resources");
    setCustomOpen(false);
    setResourceKind(nextKind);
    setNamespace("");
    setResourceQuery("");
    setSelectedRow(row);
  };

  const loadPodLogs = () => {
    if (!rpc || !selectedRow) return;
    setLogsLoading(true);
    setLogsError(null);
    setLogs(null);
    rpc
      .call<LogView>("cluster.logs", {
        cluster: cluster.name,
        pod: selectedRow.name,
        namespace: selectedRow.namespace ?? "",
        container: logContainer.trim(),
        tail: 200,
      })
      .then(setLogs)
      .catch((e) => setLogsError(e instanceof Error ? e.message : String(e)))
      .finally(() => setLogsLoading(false));
  };

  const copyYaml = () => {
    const text = objectView?.yaml;
    if (!text) return;
    if (navigator.clipboard?.writeText) void navigator.clipboard.writeText(text).catch(() => undefined);
  };

  const health = clusterHealth(overview, error);
  const activeRow = selectedRow;

  const problemCount = overview ? (overview.problemsTotal ?? overview.problems.length) : 0;
  const counts = overview ? workloadStatusCounts(overview) : undefined;
  const degradedWorkloads = counts ? (counts.degraded ?? 0) + (counts.failed ?? 0) : 0;
  const advancingWorkloads = counts ? (counts.progressing ?? 0) + (counts.paused ?? 0) : 0;
  const attention = overview ? attentionWorkloads(overview.workloads) : [];
  const attentionTotal = counts ? attentionWorkloadCount(counts) : attention.length;
  const shownAttention = attention.slice(0, OVERVIEW_ATTENTION_CAP);
  const shownProblems = overview ? overview.problems.slice(0, OVERVIEW_ATTENTION_CAP) : [];

  const unavailablePanel = (
    <div className="k8s-panel k8s-unavailable">
      <h4>No kubeconfig context for this cluster</h4>
      <p>{cluster.hint || "AgentTunnel could not find a kubeconfig context pointing at this cluster."}</p>
      <p className="hint">
        Run <code>tsh kube login {cluster.name}</code> in a terminal, or Sync Teleport to rebuild AgentTunnel's own
        kubeconfig with <code>tsh kube login --all</code>.
      </p>
      <button className="primary sm" onClick={onSync} disabled={syncing}>
        {syncing ? "Syncing Teleport…" : "Sync Teleport"}
      </button>
    </div>
  );

  const overviewPane = !overview ? (
    error ? (
      <div className="k8s-panel k8s-error-panel">
        <p className="k8s-card-msg err">{error}</p>
        <button className="ghost sm" onClick={onRefresh} disabled={loading}>
          {loading ? "Retrying…" : "Retry"}
        </button>
      </div>
    ) : (
      <div className="k8s-empty">
        {loading ? "Reading cluster health…" : "No health data yet."}
        {!loading && (
          <button className="sm k8s-empty-action" onClick={onRefresh}>
            Refresh health
          </button>
        )}
      </div>
    )
  ) : (
    <>
      {error && (
        <div className="k8s-banner warn">
          <strong>Refresh failed:</strong> {error}
        </div>
      )}
      {overview.errors && Object.keys(overview.errors).length > 0 && (
        <div className="k8s-banner warn">
          <strong>Partial data:</strong>{" "}
          {Object.entries(overview.errors)
            .map(([k, v]) => `${k}: ${v}`)
            .join(" · ")}
        </div>
      )}
      <div className="k8s-stats">
        <StatTile
          label="Nodes ready"
          value={`${overview.nodes.ready}/${overview.nodes.total}`}
          sub={overview.nodes.notReady > 0 ? `${overview.nodes.notReady} not ready` : "all ready"}
          tone={overview.nodes.notReady > 0 ? "err" : ""}
          onClick={() => openResource("nodes")}
        />
        <StatTile
          label="Pods running"
          value={`${overview.pods.running}/${overview.pods.total}`}
          sub={
            [
              overview.pods.pending > 0 ? `${overview.pods.pending} pending` : "",
              overview.pods.failed > 0 ? `${overview.pods.failed} failed` : "",
              overview.pods.restarts > 0 ? `${overview.pods.restarts} restarts` : "",
            ]
              .filter(Boolean)
              .join(" · ") || "clean"
          }
          tone={overview.pods.failed > 0 ? "err" : overview.pods.pending > 0 ? "warn" : ""}
          onClick={() => openResource("pods")}
        />
        <StatTile
          label="Workloads"
          value={`${overview.workloadsTotal ?? overview.workloads.length}`}
          sub={
            degradedWorkloads > 0
              ? `${degradedWorkloads} degraded`
              : advancingWorkloads > 0
                ? `${advancingWorkloads} rolling out`
                : "healthy"
          }
          tone={degradedWorkloads > 0 ? "err" : advancingWorkloads > 0 ? "warn" : ""}
          onClick={() => openResource("deployments")}
        />
        <StatTile
          label="Unhealthy pods"
          value={`${problemCount}`}
          sub={problemCount > 0 ? "need attention" : "none"}
          tone={problemCount > 0 ? "err" : ""}
          onClick={() => openResource("pods")}
        />
        <StatTile
          label="Warning events"
          value={`${overview.warnings.length}`}
          sub={overview.warnings.length > 0 ? "recent" : "none"}
          tone={overview.warnings.length > 0 ? "warn" : ""}
          onClick={() => openResource("events")}
        />
        <StatTile
          label="Network"
          value={`${overview.services} svc`}
          sub={`${overview.ingresses} ingress${overview.ingresses === 1 ? "" : "es"}`}
          onClick={() => openResource("services")}
        />
      </div>
      {(attentionTotal > 0 || overview.problems.length > 0) && (
        <div className="k8s-overview-grid">
          {attentionTotal > 0 && (
            <section className="k8s-section">
              <div className="k8s-section-head">
                <h4>Workloads needing attention</h4>
                <button
                  className="ghost sm"
                  onClick={() => openResource("deployments")}
                  title="Open Resources and pick a workload kind"
                >
                  Resources →
                </button>
              </div>
              {shownAttention.length > 0 && (
                <div className="k8s-table-wrap">
                  <table className="k8s-table">
                    <thead>
                      <tr>
                        <th>Kind</th>
                        <th>Namespace</th>
                        <th>Name</th>
                        <th>Ready</th>
                        <th>Status</th>
                      </tr>
                    </thead>
                    <tbody>
                      {shownAttention.map((w) => (
                        <tr
                          key={`${w.kind}/${w.namespace}/${w.name}`}
                          className="k8s-click-row"
                          {...rowProps(() => inspectRow(workloadResource(w.kind), workloadRowOf(w)))}
                        >
                          <td>{w.kind}</td>
                          <td className="k8s-mono">{w.namespace || "—"}</td>
                          <td className="k8s-mono k8s-row-name">{w.name}</td>
                          <td className="k8s-mono">
                            {w.ready}/{w.desired}
                          </td>
                          <td>
                            <span className={`k8s-pill ${workloadTone(w.status)}`}>{w.status}</span>
                          </td>
                        </tr>
                      ))}
                    </tbody>
                  </table>
                </div>
              )}
              {attentionTotal > shownAttention.length && (
                <p className="hint k8s-more">
                  {attentionTotal - shownAttention.length} more — open Resources and pick a workload kind to see them.
                </p>
              )}
            </section>
          )}
          {overview.problems.length > 0 && (
            <section className="k8s-section">
              <div className="k8s-section-head">
                <h4>
                  Unhealthy pods{problemCount > overview.problems.length ? ` (${overview.problems.length} of ${problemCount})` : ` (${problemCount})`}
                </h4>
                <button className="ghost sm" onClick={() => openResource("pods")}>
                  All pods →
                </button>
              </div>
              <ul className="k8s-issues">
                {shownProblems.map((p) => {
                  const row = podIssueRowOf(p);
                  return (
                    <li key={`${p.namespace}/${p.name}`}>
                      <button className="k8s-issue" onClick={() => inspectRow("pods", row)}>
                        <ToneDot tone={issueTone(p.reason || p.phase)} />
                        <span className="k8s-issue-name k8s-mono">
                          {p.namespace}/{p.name}
                        </span>
                        <span className={`k8s-pill ${issueTone(p.reason || p.phase)}`}>{p.reason || p.phase}</span>
                        <span className="k8s-issue-meta">
                          {[p.restarts > 0 ? `${p.restarts} restarts` : "", p.node ? `node ${p.node}` : ""].filter(Boolean).join(" · ")}
                        </span>
                      </button>
                    </li>
                  );
                })}
              </ul>
              {problemCount > shownProblems.length && (
                <p className="hint k8s-more">… and {problemCount - shownProblems.length} more — open All pods to see them.</p>
              )}
            </section>
          )}
        </div>
      )}
      {overview.nodeList.length > 0 && (
        <section className="k8s-section">
          <div className="k8s-section-head">
            <h4>Nodes</h4>
            <button className="ghost sm" onClick={() => openResource("nodes")}>
              All nodes →
            </button>
          </div>
          <div className="k8s-table-wrap">
            <table className="k8s-table">
              <thead>
                <tr>
                  <th>Node</th>
                  <th>Status</th>
                  <th>Roles</th>
                  <th>Capacity</th>
                  <th>Version</th>
                  <th>IP</th>
                  <th>Age</th>
                </tr>
              </thead>
              <tbody>
                {overview.nodeList.slice(0, OVERVIEW_ROWS_CAP).map((n) => {
                  const row = nodeRowOf(n);
                  return (
                    <tr key={n.name} className="k8s-click-row" {...rowProps(() => inspectRow("nodes", row))}>
                      <td className="k8s-mono">{n.name}</td>
                      <td>
                        <span className={`k8s-pill ${row.tone}`}>{row.status}</span>
                      </td>
                      <td>{n.roles?.join(", ") || "—"}</td>
                      <td className="k8s-mono">{[n.cpu, n.memory].filter(Boolean).join(" · ") || "—"}</td>
                      <td className="k8s-mono">{n.version || "—"}</td>
                      <td className="k8s-mono">{n.ip || "—"}</td>
                      <td>{formatAge(n.createdAt) || "—"}</td>
                    </tr>
                  );
                })}
              </tbody>
            </table>
          </div>
          {overview.nodeList.length > OVERVIEW_ROWS_CAP && (
            <p className="hint k8s-more">
              {overview.nodeList.length - OVERVIEW_ROWS_CAP} more nodes — open Resources → Nodes to see them all.
            </p>
          )}
        </section>
      )}
      {(overview.namespaces.length > 0 || overview.warnings.length > 0) && (
        <div className="k8s-overview-grid">
          {overview.namespaces.length > 0 && (
            <section className="k8s-section">
              <div className="k8s-section-head">
                <h4>Namespaces</h4>
                <button className="ghost sm" onClick={() => openResource("namespaces")}>
                  All namespaces →
                </button>
              </div>
              <div className="k8s-table-wrap">
                <table className="k8s-table">
                  <thead>
                    <tr>
                      <th>Namespace</th>
                      <th>Status</th>
                      <th>Pods</th>
                      <th>Workloads</th>
                      <th>Issues</th>
                    </tr>
                  </thead>
                  <tbody>
                    {overview.namespaces.slice(0, NAMESPACE_ROWS_CAP).map((ns) => (
                      <tr key={ns.name} className="k8s-click-row" {...rowProps(() => openResource("pods", ns.name))}>
                        <td className="k8s-mono">{ns.name}</td>
                        <td>
                          <span className="k8s-pill">{ns.status || "Active"}</span>
                        </td>
                        <td className="k8s-mono">{ns.pods}</td>
                        <td className="k8s-mono">{ns.workloads}</td>
                        <td className={`k8s-mono${ns.issues > 0 ? " k8s-err-text" : ""}`}>{ns.issues}</td>
                      </tr>
                    ))}
                  </tbody>
                </table>
              </div>
              {overview.namespaces.length > NAMESPACE_ROWS_CAP && (
                <p className="hint k8s-more">{overview.namespaces.length - NAMESPACE_ROWS_CAP} more namespaces…</p>
              )}
            </section>
          )}
          {overview.warnings.length > 0 && (
            <section className="k8s-section">
              <div className="k8s-section-head">
                <h4>Recent warning events</h4>
                <button className="ghost sm" onClick={() => openResource("events")}>
                  All events →
                </button>
              </div>
              <ul className="k8s-events">
                {overview.warnings.slice(0, OVERVIEW_ATTENTION_CAP).map((e, i) => (
                  <li key={`${e.reason}-${e.name ?? ""}-${i}`} className="k8s-event">
                    <span className="k8s-pill warn">{e.reason}</span>
                    <span className="k8s-event-body">
                      <span className="k8s-event-msg">{e.message}</span>
                      <span className="k8s-event-meta">
                        {[
                          e.namespace,
                          [e.kind, e.name].filter(Boolean).join("/"),
                          e.count && e.count > 1 ? `x${e.count}` : "",
                          e.lastSeen ? formatAge(e.lastSeen) : "",
                        ]
                          .filter(Boolean)
                          .join(" · ")}
                      </span>
                    </span>
                  </li>
                ))}
              </ul>
              {overview.warnings.length > OVERVIEW_ATTENTION_CAP && (
                <p className="hint k8s-more">
                  Showing the first {OVERVIEW_ATTENTION_CAP} — open All events to see more.
                </p>
              )}
            </section>
          )}
        </div>
      )}
    </>
  );

  const kindGroups = RESOURCE_GROUPS.map((g) => ({
    group: g,
    kinds: RESOURCE_KINDS.filter((k) => k.group === g),
  }));
  const hasNSColumn = visibleRows.some((r) => r.namespace);
  const listMeta = resources
    ? `${resources.total} ${kind.label.toLowerCase()}${resources.namespace ? ` in ${resources.namespace}` : ""}${
        resources.truncated ? ` (showing first ${resources.rows.length})` : ""
      }${resourceQuery.trim() ? ` · ${visibleRows.length} matching` : ""}`
    : "";

  const resourcesPane = (
    <>
      <div className="k8s-explorer-toolbar">
        <div className="k8s-explorer-filters">
          <select
            className="k8s-kind-select"
            value={customOpen ? "__custom__" : resourceKind}
            onChange={(e) => {
              const value = e.target.value;
              if (value === "__custom__") {
                setCustomOpen(true);
                return;
              }
              setCustomOpen(false);
              setSelectedRow(null);
              setResourceKind(value);
              setResourceQuery("");
            }}
            aria-label="Resource kind"
          >
            {kindGroups.map(({ group, kinds }) => (
              <optgroup key={group} label={group}>
                {kinds.map((k) => (
                  <option key={k.value} value={k.value}>
                    {k.label}
                  </option>
                ))}
              </optgroup>
            ))}
            <option value="__custom__">Other resource…</option>
          </select>
          <select
            className="k8s-ns-select"
            value={namespaced ? namespace : ""}
            onChange={(e) => {
              setNamespace(e.target.value);
              setSelectedRow(null);
            }}
            disabled={!namespaced}
            title={namespaced ? "Filter by namespace" : "This resource is cluster-scoped"}
            aria-label="Namespace"
          >
            <option value="">All namespaces</option>
            {namespaceChoices.map((n) => (
              <option key={n} value={n}>
                {n}
              </option>
            ))}
          </select>
          <input
            className="k8s-resource-search"
            placeholder={`Filter ${kind.label.toLowerCase()}…`}
            value={resourceQuery}
            onChange={(e) => setResourceQuery(e.target.value)}
            aria-label="Filter resources"
          />
        </div>
        <div className="k8s-explorer-actions">
          <button
            className="ghost sm"
            onClick={() => setResourcesReload((n) => n + 1)}
            disabled={resourcesLoading}
            title="Refresh this resource list"
          >
            {resourcesLoading && resources ? "Refreshing…" : "Refresh"}
          </button>
          <button
            className="sm"
            onClick={() =>
              void runAction("send-list", () =>
                onSendContext({
                  cluster: cluster.name,
                  resource: resourceKind,
                  namespace: effectiveNamespace || undefined,
                }),
              )
            }
            disabled={busy !== null}
          >
            {busy === "send-list" ? "Preparing…" : "Send list to thread"}
          </button>
        </div>
      </div>
      {customOpen && (
        <form
          className="k8s-custom-kind"
          onSubmit={(e) => {
            e.preventDefault();
            const value = customValue.trim().toLowerCase();
            if (!value) return;
            setSelectedRow(null);
            setResourceKind(value);
            setResourceQuery("");
          }}
        >
          <input
            value={customValue}
            onChange={(e) => setCustomValue(e.target.value)}
            placeholder="Any kubectl resource, e.g. certificates.cert-manager.io"
            aria-label="Custom resource kind"
          />
          <button className="sm" type="submit" disabled={!customValue.trim()}>
            View
          </button>
        </form>
      )}
      <div className={`k8s-explorer${activeRow ? " has-detail" : ""}`}>
        <div className="k8s-resource-list">
          {resourcesError ? (
            <div className="k8s-panel k8s-error-panel">
              <p className="k8s-card-msg err">{resourcesError}</p>
              <button className="ghost sm" onClick={() => setResourcesReload((n) => n + 1)}>
                Retry
              </button>
            </div>
          ) : resourcesLoading && !resources ? (
            <div className="k8s-empty">Reading {kind.label.toLowerCase()}…</div>
          ) : resources && resources.rows.length === 0 ? (
            <div className="k8s-empty">
              No {kind.label.toLowerCase()} found{resources.namespace ? ` in ${resources.namespace}` : ""}.
            </div>
          ) : visibleRows.length === 0 && resources ? (
            <div className="k8s-empty">
              No {kind.label.toLowerCase()} match “{resourceQuery.trim()}”.
            </div>
          ) : resources ? (
            <>
              <div className="k8s-list-meta">
                <span className="hint">{listMeta}</span>
                {resourcesLoading && <span className="hint">refreshing…</span>}
              </div>
              <div className="k8s-table-wrap">
                <table className="k8s-table">
                  <thead>
                    <tr>
                      {hasNSColumn && <th>Namespace</th>}
                      <th>Name</th>
                      <th>Status</th>
                      <th>Detail</th>
                      <th>Age</th>
                    </tr>
                  </thead>
                  <tbody>
                    {visibleRows.map((r) => {
                      const selected =
                        activeRow != null && activeRow.name === r.name && (activeRow.namespace ?? "") === (r.namespace ?? "");
                      return (
                        <tr
                          key={`${r.namespace ?? ""}/${r.name}`}
                          className={`k8s-click-row${selected ? " on" : ""}`}
                          aria-selected={selected}
                          {...rowProps(() => setSelectedRow(r))}
                        >
                          {hasNSColumn && <td className="k8s-mono">{r.namespace || "—"}</td>}
                          <td className="k8s-mono k8s-row-name">{r.name}</td>
                          <td>
                            <span className={`k8s-pill${r.tone ? ` ${r.tone}` : ""}`}>{r.status || r.kind}</span>
                          </td>
                          <td className="k8s-row-detail">{r.detail || "—"}</td>
                          <td>{formatAge(r.createdAt) || "—"}</td>
                        </tr>
                      );
                    })}
                  </tbody>
                </table>
              </div>
            </>
          ) : null}
        </div>
        {activeRow && (
          <aside className="k8s-pane" aria-label="Resource details">
            <div className="k8s-pane-head">
              <div className="k8s-pane-title">
                <span className="k8s-pane-kind">
                  {activeRow.kind}
                  {activeRow.status ? ` · ${activeRow.status}` : ""}
                </span>
                <h4>
                  {activeRow.namespace ? `${activeRow.namespace}/` : ""}
                  {activeRow.name}
                </h4>
              </div>
              <button className="ghost sm" onClick={() => setSelectedRow(null)} aria-label="Close details">
                ×
              </button>
            </div>
            <div className="k8s-pane-actions">
              <button
                className="primary sm"
                onClick={() =>
                  void runAction("ask-row", () =>
                    onAsk(
                      {
                        cluster: cluster.name,
                        resource: resourceKind,
                        name: activeRow.name,
                        namespace: activeRow.namespace ?? "",
                      },
                      "Explain this resource, call out anything wrong or unusual, and suggest what to check next.",
                    ),
                  )
                }
                disabled={busy !== null}
              >
                {busy === "ask-row" ? "Starting…" : "Ask AI"}
              </button>
              <button
                className="sm"
                onClick={() =>
                  void runAction("send-row", () =>
                    onSendContext({
                      cluster: cluster.name,
                      resource: resourceKind,
                      name: activeRow.name,
                      namespace: activeRow.namespace ?? "",
                    }),
                  )
                }
                disabled={busy !== null}
              >
                {busy === "send-row" ? "Preparing…" : "Send to thread"}
              </button>
              <button className="ghost sm" onClick={copyYaml} disabled={!objectView} title="Copy YAML to clipboard">
                Copy YAML
              </button>
            </div>
            {resourceKind === "secrets" && <p className="hint">Secret values are redacted.</p>}
            <div className="k8s-code-wrap">
              {objectLoading ? (
                <div className="k8s-empty">Loading YAML…</div>
              ) : objectError ? (
                <p className="k8s-card-msg err">{objectError}</p>
              ) : objectView ? (
                <pre className="k8s-yaml">{objectView.yaml}</pre>
              ) : (
                <div className="k8s-empty">No object loaded.</div>
              )}
            </div>
            {(resourceKind === "pods" || activeRow.kind === "Pod") && (
              <div className="k8s-logs-section">
                <div className="k8s-logs-head">
                  <h5>Logs</h5>
                  <form
                    className="k8s-log-controls"
                    onSubmit={(e) => {
                      e.preventDefault();
                      loadPodLogs();
                    }}
                  >
                    <input
                      value={logContainer}
                      onChange={(e) => setLogContainer(e.target.value)}
                      placeholder="container (optional)"
                      aria-label="Container name"
                    />
                    <button className="sm" type="submit" disabled={logsLoading}>
                      {logsLoading ? "Loading…" : "Load logs"}
                    </button>
                  </form>
                </div>
                {logsError && <p className="k8s-card-msg err">{logsError}</p>}
                {logs && <pre className="k8s-yaml k8s-log-pre">{logs.logs || "(no logs)"}</pre>}
                {logs?.truncated && <p className="hint">Log output truncated.</p>}
              </div>
            )}
          </aside>
        )}
      </div>
    </>
  );

  const metaBits = [
    cluster.teleportCluster ? `Teleport cluster ${cluster.teleportCluster}` : "",
    cluster.proxy ? `via ${cluster.proxy}` : "",
    cluster.context ? `context ${cluster.context}` : "",
    cluster.server ? hostOf(cluster.server) : "",
    overview?.version ? `Kubernetes ${overview.version}` : "",
    overview?.fetchedAt ? `snapshot ${formatAge(overview.fetchedAt)}${loading ? " · refreshing…" : ""}` : "",
    ...clusterLabelPairs(cluster.labels).map((b) => `${b.key}=${b.value}`),
  ].filter(Boolean);

  return (
    <div className="k8s-detail">
      <header className="k8s-detail-header">
        <div className="k8s-detail-head">
          <div className="k8s-title-row">
            <ToneDot tone={health.tone} />
            <h3>{cluster.name}</h3>
            {cluster.accessible && <span className={`k8s-tone ${health.tone}`}>{health.label}</span>}
            {cluster.source === "teleport" && <span className="k8s-chip accent">Teleport</span>}
            {cluster.current && <span className="k8s-chip">current context</span>}
            {cluster.selected && <span className="k8s-chip">tsh selected</span>}
          </div>
          {cluster.accessible && (
            <div className="k8s-detail-actions">
              <button className="ghost sm" onClick={onRefresh} disabled={loading}>
                {loading ? "Refreshing…" : "Refresh health"}
              </button>
              <button
                className="sm"
                onClick={() => void runAction("send", () => onSendContext({ cluster: cluster.name }))}
                disabled={busy !== null}
              >
                {busy === "send" ? "Preparing…" : "Send to thread"}
              </button>
            </div>
          )}
          <p className="k8s-meta">{metaBits.join(" · ") || "kubeconfig cluster"}</p>
          {cluster.accessible && (
            <form className="k8s-ask" onSubmit={submitAsk}>
              <input
                value={ask}
                onChange={(e) => setAsk(e.target.value)}
                placeholder="Ask AI about this cluster…"
                aria-label="Ask AI about this cluster"
              />
              <button className="primary sm" type="submit" disabled={busy !== null}>
                {busy === "ask" ? "Starting…" : "Ask AI"}
              </button>
            </form>
          )}
        </div>
        {cluster.accessible && (
          <div className="k8s-tabs" role="tablist" aria-label="Cluster views">
            <div className={`tab${tab === "overview" ? " on" : ""}`} {...tabProps(tab === "overview", () => setTab("overview"))}>
              Overview
            </div>
            <div className={`tab${tab === "resources" ? " on" : ""}`} {...tabProps(tab === "resources", () => setTab("resources"))}>
              Resources
            </div>
          </div>
        )}
      </header>
      {!cluster.accessible ? (
        unavailablePanel
      ) : (
        <div className="k8s-tab-body">{tab === "overview" ? overviewPane : resourcesPane}</div>
      )}
    </div>
  );
}

function ThreadPicker({
  title,
  text,
  threads,
  onClose,
  onAttach,
  onNewDraft,
}: {
  title: string;
  text: string;
  threads: ThreadOption[];
  onClose: () => void;
  onAttach: (threadId: string) => void;
  onNewDraft: (text: string) => void;
}) {
  const [query, setQuery] = useState("");
  useEscapeClose(onClose);
  const shown = useMemo(() => {
    const q = query.trim().toLowerCase();
    const list = q ? threads.filter((t) => (t.title || "").toLowerCase().includes(q)) : threads;
    return list.slice(0, PICKER_ROWS_CAP);
  }, [threads, query]);
  return (
    <ModalSheet label="Send cluster context to a thread" onDismiss={onClose} className="k8s-picker-sheet">
      <div className="k8s-picker-head">
        <div>
          <h3>Send to thread</h3>
          <p className="hint">{title}</p>
        </div>
        <button className="ghost sm" onClick={onClose}>
          Close
        </button>
      </div>
      <button className="primary k8s-picker-new" onClick={() => onNewDraft(text)}>
        Start a new thread with this context
      </button>
      <input
        className="k8s-picker-search"
        placeholder="Filter threads…"
        value={query}
        onChange={(e) => setQuery(e.target.value)}
        aria-label="Filter threads"
        autoFocus
      />
      {threads.length === 0 ? (
        <p className="hint">No threads yet — start a new one above.</p>
      ) : shown.length === 0 ? (
        <p className="hint">No threads match “{query.trim()}”.</p>
      ) : (
        <ul className="k8s-picker-list">
          {shown.map((t) => (
            <li key={t.id}>
              <button className="k8s-picker-row" onClick={() => onAttach(t.id)}>
                <span className="k8s-picker-title">{t.title || "Untitled thread"}</span>
                <span className="k8s-picker-meta">{t.general ? "General" : "Project"}</span>
              </button>
            </li>
          ))}
        </ul>
      )}
      <p className="hint k8s-picker-note">The context is added to the thread's draft; add your task and send.</p>
    </ModalSheet>
  );
}

export const ClustersPage = memo(function ClustersPage({
  rpc,
  threads,
  onStartThread,
  onNewThreadDraft,
  onAttachContext,
}: ClustersPageProps) {
  const [inventory, setInventory] = useState<InventoryView | null>(null);
  const [listLoading, setListLoading] = useState(true);
  const [listError, setListError] = useState<string | null>(null);
  const [notice, setNotice] = useState<Notice | null>(null);
  const [syncing, setSyncing] = useState(false);
  const [query, setQuery] = useState("");
  const [selected, setSelected] = useState("all");
  const [overviews, setOverviews] = useState<Record<string, ClusterOverview>>({});
  const [overviewLoading, setOverviewLoading] = useState<Record<string, boolean>>({});
  const [overviewErrors, setOverviewErrors] = useState<Record<string, string>>({});
  const [picker, setPicker] = useState<{ title: string; text: string } | null>(null);
  const invSeq = useRef(0);
  const ovSeq = useRef(0);

  const loadOverviews = useCallback(
    async (clusters: ClusterInfo[]) => {
      if (!rpc) return;
      const seq = ++ovSeq.current;
      const accessible = clusters.filter((c) => c.accessible);
      setOverviewLoading((prev) => {
        const next = { ...prev };
        for (const c of accessible) next[c.name] = true;
        return next;
      });
      let cursor = 0;
      const worker = async (): Promise<void> => {
        while (cursor < accessible.length && seq === ovSeq.current) {
          const cluster = accessible[cursor++];
          try {
            const ov = await rpc.call<ClusterOverview>("cluster.overview", { cluster: cluster.name });
            if (seq !== ovSeq.current) return;
            setOverviews((prev) => ({ ...prev, [cluster.name]: ov }));
            setOverviewErrors((prev) => {
              if (!(cluster.name in prev)) return prev;
              const next = { ...prev };
              delete next[cluster.name];
              return next;
            });
          } catch (e) {
            if (seq !== ovSeq.current) return;
            setOverviews((prev) => {
              if (!(cluster.name in prev)) return prev;
              const next = { ...prev };
              delete next[cluster.name];
              return next;
            });
            setOverviewErrors((prev) => ({ ...prev, [cluster.name]: e instanceof Error ? e.message : String(e) }));
          } finally {
            if (seq === ovSeq.current) {
              setOverviewLoading((prev) => ({ ...prev, [cluster.name]: false }));
            }
          }
        }
      };
      await Promise.all(Array.from({ length: Math.min(OVERVIEW_AT_ONCE, accessible.length) }, () => worker()));
    },
    [rpc],
  );

  const loadList = useCallback(
    async (refresh: boolean) => {
      if (!rpc) return;
      const seq = ++invSeq.current;
      setListLoading(true);
      setListError(null);
      try {
        const inv = await rpc.call<InventoryView>("cluster.list", { refresh });
        if (seq !== invSeq.current) return;
        setInventory(inv);
        setListLoading(false);
        void loadOverviews(inv.clusters);
      } catch (e) {
        if (seq !== invSeq.current) return;
        setListError(e instanceof Error ? e.message : String(e));
        setListLoading(false);
      }
    },
    [rpc, loadOverviews],
  );

  useEffect(() => {
    setInventory(null);
    setOverviews({});
    setOverviewLoading({});
    setOverviewErrors({});
    setSelected("all");
    setNotice(null);
    setPicker(null);
    void loadList(false);
  }, [loadList]);

  useEffect(() => {
    if (!rpc) return;
    return rpc.onReconnect(() => {
      void loadList(true);
    });
  }, [rpc, loadList]);

  const refreshOne = useCallback(
    async (name: string) => {
      if (!rpc) return;
      setOverviewLoading((prev) => ({ ...prev, [name]: true }));
      try {
        const ov = await rpc.call<ClusterOverview>("cluster.overview", { cluster: name });
        setOverviews((prev) => ({ ...prev, [name]: ov }));
        setOverviewErrors((prev) => {
          if (!(name in prev)) return prev;
          const next = { ...prev };
          delete next[name];
          return next;
        });
      } catch (e) {
        setOverviews((prev) => {
          if (!(name in prev)) return prev;
          const next = { ...prev };
          delete next[name];
          return next;
        });
        setOverviewErrors((prev) => ({ ...prev, [name]: e instanceof Error ? e.message : String(e) }));
      } finally {
        setOverviewLoading((prev) => ({ ...prev, [name]: false }));
      }
    },
    [rpc],
  );

  const syncTeleport = useCallback(async () => {
    if (!rpc || syncing) return;
    setSyncing(true);
    setNotice(null);
    try {
      const inv = await rpc.call<InventoryView>("cluster.sync", {});
      ++invSeq.current;
      setInventory(inv);
      setListError(null);
      setNotice({
        tone: "ok",
        text: inv.teleport.syncedAt
          ? `Teleport kubeconfig synced (${new Date(inv.teleport.syncedAt).toLocaleString()}).`
          : "Teleport kubeconfig synced.",
      });
      void loadOverviews(inv.clusters);
    } catch (e) {
      setNotice({ tone: "err", text: e instanceof Error ? e.message : String(e) });
    } finally {
      setSyncing(false);
    }
  }, [rpc, syncing, loadOverviews]);

  const fetchContext = useCallback(
    async (req: ContextRequest): Promise<ContextView | null> => {
      if (!rpc) return null;
      try {
        return await rpc.call<ContextView>("cluster.context", req);
      } catch (e) {
        setNotice({ tone: "err", text: e instanceof Error ? e.message : String(e) });
        return null;
      }
    },
    [rpc],
  );

  const askWithContext = useCallback(
    async (req: ContextRequest, question: string) => {
      const ctx = await fetchContext(req);
      if (!ctx) return;
      const text =
        question.trim() || "Help me understand this cluster's current state and call out anything that needs attention.";
      await onStartThread(`${ctx.text}\n\n## Request\n${text}`);
    },
    [fetchContext, onStartThread],
  );

  const sendContext = useCallback(
    async (req: ContextRequest) => {
      const ctx = await fetchContext(req);
      if (ctx) setPicker({ title: ctx.title, text: ctx.text });
    },
    [fetchContext],
  );

  const clusters = useMemo(() => inventory?.clusters ?? [], [inventory]);
  const filteredClusters = useMemo(() => clusters.filter((c) => clusterMatchesQuery(c, query)), [clusters, query]);
  const summary = useMemo(() => fleetSummary(clusters, overviews, overviewErrors), [clusters, overviews, overviewErrors]);
  const selectedCluster = selected === "all" ? null : (clusters.find((c) => c.name === selected) ?? null);

  useEffect(() => {
    if (selected !== "all" && inventory && !inventory.clusters.some((c) => c.name === selected)) {
      setSelected("all");
    }
  }, [inventory, selected]);

  const teleport = inventory?.teleport;
  const banner = teleport ? (
    !teleport.available ? (
      <div className="k8s-banner warn">
        <strong>Teleport CLI not found.</strong>{" "}
        {teleport.message || "Install tsh and put it on PATH to manage clusters through Teleport."} Showing kubeconfig
        clusters only.
      </div>
    ) : !teleport.loggedIn ? (
      <div className="k8s-banner warn">
        <strong>Teleport:</strong> {teleport.message || "not logged in"}. Run <code>tsh login</code> in a terminal, then{" "}
        <button className="k8s-link" onClick={() => void syncTeleport()} disabled={syncing}>
          Sync Teleport
        </button>
        .
      </div>
    ) : teleport.message ? (
      <div className="k8s-banner warn">
        <strong>Teleport:</strong> {teleport.message}
        {!teleport.syncedAt && (
          <>
            {" "}
            Run <code>tsh kube login --all</code> or Sync Teleport to create kubeconfig contexts.
          </>
        )}
      </div>
    ) : !teleport.syncedAt ? (
      <div className="k8s-banner">
        <strong>Teleport:</strong> {teleport.user}@{teleport.proxy} is logged in. Sync Teleport runs{" "}
        <code>tsh kube login --all</code> into AgentTunnel's own kubeconfig so every cluster becomes reachable.
      </div>
    ) : null
  ) : null;

  return (
    <div className="k8s-page">
      {notice && (
        <div className={`k8s-notice ${notice.tone}`} role={notice.tone === "err" ? "alert" : "status"}>
          <span>{notice.text}</span>
          <button className="ghost sm" onClick={() => setNotice(null)} aria-label="Dismiss notice">
            ×
          </button>
        </div>
      )}
      <div className="k8s-toolbar">
        <TeleportBadge teleport={teleport} />
        <input
          className="k8s-search"
          value={query}
          onChange={(e) => setQuery(e.target.value)}
          placeholder="Filter clusters…"
          aria-label="Filter clusters"
        />
        <div className="k8s-toolbar-actions">
          <button
            className="ghost sm"
            onClick={() => void loadList(true)}
            disabled={listLoading}
            title="Refresh clusters and health"
          >
            {listLoading ? "Refreshing…" : "Refresh"}
          </button>
          <button
            className="sm"
            onClick={() => void syncTeleport()}
            disabled={syncing || !teleport?.available || listLoading}
            title="Run tsh kube login --all into AgentTunnel's own kubeconfig"
          >
            {syncing ? "Syncing Teleport…" : "Sync Teleport"}
          </button>
        </div>
      </div>
      {banner}
      {listError && (
        <div className="k8s-notice err" role="alert">
          <span>{listError}</span>
          <button className="ghost sm" onClick={() => void loadList(true)}>
            Retry
          </button>
        </div>
      )}
      {!inventory && !listError && (
        <div className="k8s-empty">{listLoading ? "Loading clusters…" : "No cluster data yet."}</div>
      )}
      {inventory && clusters.length === 0 && (
        <div className="k8s-empty-card">
          <h3>No Kubernetes clusters found</h3>
          <p className="hint">
            AgentTunnel reads clusters from Teleport (<code>tsh kube ls</code>) and your kubeconfig (
            <code>~/.kube/config</code> or <code>KUBECONFIG</code>). If you use Teleport, log in with <code>tsh login</code>{" "}
            and Sync Teleport, or run <code>tsh kube login --all</code>.
          </p>
        </div>
      )}
      {inventory && clusters.length > 0 && (
        <div className="k8s-layout">
          <aside className="k8s-side" aria-label="Clusters">
            <button
              className={`k8s-side-all${selected === "all" ? " on" : ""}`}
              onClick={() => setSelected("all")}
              aria-pressed={selected === "all"}
            >
              <span className="k8s-side-name">All clusters</span>
              <span className="k8s-side-sub">
                {summary.loaded}/{summary.accessible} reporting · {summary.clusters} total
              </span>
            </button>
            <ul className="k8s-side-list">
              {filteredClusters.map((c) => {
                const h = clusterHealth(overviews[c.name], overviewErrors[c.name]);
                const problemCount = overviews[c.name] ? (overviews[c.name].problemsTotal ?? overviews[c.name].problems.length) : 0;
                return (
                  <li key={c.name}>
                    <button
                      className={`k8s-side-row${selected === c.name ? " on" : ""}`}
                      onClick={() => setSelected(c.name)}
                      aria-current={selected === c.name ? "true" : undefined}
                    >
                      <ToneDot tone={h.tone} />
                      <span className="k8s-side-main">
                        <span className="k8s-side-name">{c.name}</span>
                        <span className="k8s-side-sub">
                          {c.source === "teleport"
                            ? `Teleport${c.teleportCluster ? ` · ${c.teleportCluster}` : ""}`
                            : c.context
                              ? `context ${c.context}`
                              : "kubeconfig"}
                        </span>
                      </span>
                      {!c.accessible ? (
                        <span className="k8s-side-badge warn">no access</span>
                      ) : problemCount > 0 ? (
                        <span className="k8s-side-badge err">{problemCount}</span>
                      ) : null}
                    </button>
                  </li>
                );
              })}
            </ul>
            {filteredClusters.length === 0 && query.trim() !== "" && (
              <p className="hint k8s-side-empty">No clusters match “{query.trim()}”.</p>
            )}
            <div className="k8s-side-foot">
              <span>
                <b>
                  {summary.nodesReady}/{summary.nodes}
                </b>{" "}
                nodes ready
              </span>
              <span>
                <b>
                  {summary.podsRunning}/{summary.pods}
                </b>{" "}
                pods running
              </span>
              {summary.problems > 0 && (
                <span className="k8s-err-text">
                  <b>{summary.problems}</b> unhealthy pods
                </span>
              )}
              {summary.warnings > 0 && (
                <span className="k8s-warn-text">
                  <b>{summary.warnings}</b> warnings
                </span>
              )}
            </div>
          </aside>
          <div className="k8s-main">
            {selectedCluster ? (
              <ClusterDetail
                key={selectedCluster.name}
                rpc={rpc}
                cluster={selectedCluster}
                overview={overviews[selectedCluster.name]}
                loading={!!overviewLoading[selectedCluster.name]}
                error={overviewErrors[selectedCluster.name]}
                syncing={syncing}
                onRefresh={() => void refreshOne(selectedCluster.name)}
                onSync={() => void syncTeleport()}
                onAsk={askWithContext}
                onSendContext={sendContext}
              />
            ) : (
              <AllClusters
                clusters={filteredClusters}
                summary={summary}
                overviews={overviews}
                overviewLoading={overviewLoading}
                overviewErrors={overviewErrors}
                onOpen={setSelected}
              />
            )}
          </div>
        </div>
      )}
      {picker && (
        <ThreadPicker
          title={picker.title}
          text={picker.text}
          threads={threads}
          onClose={() => setPicker(null)}
          onNewDraft={() => {
            const current = picker;
            setPicker(null);
            if (current) void onNewThreadDraft(current.text);
          }}
          onAttach={(threadId) => {
            const current = picker;
            setPicker(null);
            if (current) void onAttachContext(threadId, current.text);
          }}
        />
      )}
    </div>
  );
});
