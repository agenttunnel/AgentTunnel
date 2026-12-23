/**
 * Kubernetes clusters page data: wire types the daemon's cluster.* RPCs return,
 * the resource catalog, and the pure helpers the page and its tests share.
 */

export type TeleportStatus = {
  available: boolean;
  loggedIn: boolean;
  proxy?: string;
  user?: string;
  cluster?: string;
  validUntil?: string;
  syncedAt?: string;
  message?: string;
};

export type ClusterInfo = {
  name: string;
  source: string;
  teleportCluster?: string;
  proxy?: string;
  scope?: string;
  labels?: Record<string, string>;
  server?: string;
  context?: string;
  namespace?: string;
  current?: boolean;
  selected?: boolean;
  accessible: boolean;
  hint?: string;
};

export type InventoryView = {
  teleport: TeleportStatus;
  clusters: ClusterInfo[];
  fetchedAt: string;
};

export type NodeStats = { total: number; ready: number; notReady: number };
export type PodStats = {
  total: number;
  running: number;
  pending: number;
  failed: number;
  succeeded: number;
  unknown: number;
  restarts: number;
};
export type NamespaceSummary = {
  name: string;
  status?: string;
  pods: number;
  workloads: number;
  issues: number;
};
export type NodeDetail = {
  name: string;
  ready: boolean;
  roles?: string[];
  version?: string;
  cpu?: string;
  memory?: string;
  ip?: string;
  unschedulable?: boolean;
  createdAt?: string;
};
export type WorkloadSummary = {
  kind: string;
  namespace?: string;
  name: string;
  ready: number;
  desired: number;
  available?: number;
  status: string;
  createdAt?: string;
};
export type PodIssue = {
  namespace: string;
  name: string;
  phase: string;
  reason?: string;
  restarts: number;
  node?: string;
};
export type EventSummary = {
  namespace?: string;
  kind?: string;
  name?: string;
  reason: string;
  message: string;
  count?: number;
  lastSeen?: string;
  type?: string;
};
export type ClusterOverview = {
  cluster: string;
  source: string;
  teleportCluster?: string;
  proxy?: string;
  server?: string;
  version?: string;
  fetchedAt: string;
  namespaces: NamespaceSummary[];
  nodes: NodeStats;
  nodeList: NodeDetail[];
  pods: PodStats;
  workloads: WorkloadSummary[];
  workloadsTotal?: number;
  workloadCounts?: Record<string, number>;
  workloadsTruncated?: boolean;
  services: number;
  ingresses: number;
  warnings: EventSummary[];
  problems: PodIssue[];
  problemsTotal?: number;
  errors?: Record<string, string>;
};

export type Tone = "ok" | "warn" | "err" | "";
export type ResourceRow = {
  kind: string;
  name: string;
  namespace?: string;
  status?: string;
  detail?: string;
  tone?: Tone;
  createdAt?: string;
};
export type ResourceList = {
  cluster: string;
  resource: string;
  namespace?: string;
  allNamespaces: boolean;
  rows: ResourceRow[];
  total: number;
  truncated?: boolean;
};
export type ObjectView = {
  cluster: string;
  resource: string;
  name: string;
  namespace?: string;
  yaml: string;
};
export type LogView = { logs: string; truncated?: boolean };
export type ContextView = { cluster: string; title: string; text: string };

/** The viewer's resource browser catalog; the daemon accepts any valid kind. */
export type ResourceGroup = "Workloads" | "Network" | "Cluster" | "Storage" | "Config" | "Other";
export type ResourceKind = {
  value: string;
  label: string;
  group: ResourceGroup;
  namespaced: boolean;
};

export const RESOURCE_KINDS: ResourceKind[] = [
  { value: "pods", label: "Pods", group: "Workloads", namespaced: true },
  { value: "deployments", label: "Deployments", group: "Workloads", namespaced: true },
  { value: "statefulsets", label: "Stateful sets", group: "Workloads", namespaced: true },
  { value: "daemonsets", label: "Daemon sets", group: "Workloads", namespaced: true },
  { value: "replicasets", label: "Replica sets", group: "Workloads", namespaced: true },
  { value: "jobs", label: "Jobs", group: "Workloads", namespaced: true },
  { value: "cronjobs", label: "Cron jobs", group: "Workloads", namespaced: true },
  { value: "services", label: "Services", group: "Network", namespaced: true },
  { value: "ingresses", label: "Ingresses", group: "Network", namespaced: true },
  { value: "networkpolicies", label: "Network policies", group: "Network", namespaced: true },
  { value: "events", label: "Events", group: "Cluster", namespaced: true },
  { value: "nodes", label: "Nodes", group: "Cluster", namespaced: false },
  { value: "namespaces", label: "Namespaces", group: "Cluster", namespaced: false },
  { value: "persistentvolumeclaims", label: "Persistent volume claims", group: "Storage", namespaced: true },
  { value: "persistentvolumes", label: "Persistent volumes", group: "Storage", namespaced: false },
  { value: "storageclasses", label: "Storage classes", group: "Storage", namespaced: false },
  { value: "configmaps", label: "Config maps", group: "Config", namespaced: true },
  { value: "secrets", label: "Secrets", group: "Config", namespaced: true },
  { value: "serviceaccounts", label: "Service accounts", group: "Config", namespaced: true },
  { value: "resourcequotas", label: "Resource quotas", group: "Config", namespaced: true },
  { value: "limitranges", label: "Limit ranges", group: "Config", namespaced: true },
  { value: "horizontalpodautoscalers", label: "Horizontal pod autoscalers", group: "Config", namespaced: true },
  { value: "poddisruptionbudgets", label: "Pod disruption budgets", group: "Config", namespaced: true },
];

export const RESOURCE_GROUPS: ResourceGroup[] = ["Workloads", "Network", "Cluster", "Storage", "Config"];

const RESOURCE_BY_VALUE = new Map(RESOURCE_KINDS.map((k) => [k.value, k] as const));

export function resourceKindInfo(resource: string): ResourceKind {
  return RESOURCE_BY_VALUE.get(resource) ?? { value: resource, label: resource, group: "Other", namespaced: true };
}

export function clusterLabelPairs(labels?: Record<string, string>): { key: string; value: string }[] {
  if (!labels) return [];
  return Object.keys(labels)
    .sort()
    .map((key) => ({ key, value: labels[key] }));
}

export function formatLabels(labels?: Record<string, string>): string {
  return clusterLabelPairs(labels)
    .map(({ key, value }) => `${key}=${value}`)
    .join(", ");
}

export function clusterMatchesQuery(c: ClusterInfo, query: string): boolean {
  const q = query.trim().toLowerCase();
  if (!q) return true;
  const haystack = [
    c.name,
    c.teleportCluster ?? "",
    c.proxy ?? "",
    c.scope ?? "",
    c.context ?? "",
    c.server ?? "",
    formatLabels(c.labels),
  ]
    .join(" ")
    .toLowerCase();
  return q
    .split(/\s+/)
    .every((word) => haystack.includes(word));
}

export function filterResourceRows(rows: ResourceRow[], query: string): ResourceRow[] {
  const q = query.trim().toLowerCase();
  if (!q) return rows;
  const words = q.split(/\s+/);
  return rows.filter((r) => {
    const haystack = `${r.kind} ${r.namespace ?? ""} ${r.name} ${r.status ?? ""} ${r.detail ?? ""}`.toLowerCase();
    return words.every((word) => haystack.includes(word));
  });
}

export function formatAge(iso: string | undefined, now: number = Date.now()): string {
  if (!iso) return "";
  const at = Date.parse(iso);
  if (Number.isNaN(at)) return "";
  const sec = Math.max(0, Math.floor((now - at) / 1000));
  if (sec < 60) return `${sec}s`;
  const min = Math.floor(sec / 60);
  if (min < 60) return `${min}m`;
  const hr = Math.floor(min / 60);
  if (hr < 24) return `${hr}h`;
  const days = Math.floor(hr / 24);
  if (days < 30) return `${days}d`;
  const months = Math.floor(days / 30);
  if (months < 12) return `${months}mo`;
  return `${Math.floor(months / 12)}y`;
}

export function workloadTone(status: string): Tone {
  switch (status) {
    case "healthy":
    case "complete":
    case "scaled":
      return "ok";
    case "progressing":
    case "paused":
    case "running":
    case "pending":
      return "warn";
    case "degraded":
    case "failed":
      return "err";
    default:
      return "";
  }
}

export function issueTone(reason: string): "err" | "warn" {
  switch (reason) {
    case "Pending":
    case "Unknown":
    case "ContainerCreating":
    case "PodInitializing":
    case "Unschedulable":
      return "warn";
  }
  return "err";
}

export type ClusterHealth = {
  tone: "ok" | "warn" | "err" | "idle";
  label: string;
  problems: number;
  degraded: number;
  advancing: number;
  warnings: number;
  partialErrors: number;
};

/** Workloads by status. The daemon sends counts before truncating the list. */
export function workloadStatusCounts(ov: ClusterOverview): Record<string, number> {
  if (ov.workloadCounts) return ov.workloadCounts;
  const out: Record<string, number> = {};
  for (const w of ov.workloads) out[w.status] = (out[w.status] ?? 0) + 1;
  return out;
}

const ATTENTION_WORKLOAD_RANK: Record<string, number> = {
  failed: 0,
  degraded: 1,
  progressing: 2,
  paused: 3,
};

/** Workloads needing attention, most severe first. Same-status order is kept. */
export function attentionWorkloads(workloads: WorkloadSummary[]): WorkloadSummary[] {
  return workloads
    .filter((w) => w.status in ATTENTION_WORKLOAD_RANK)
    .sort((a, b) => ATTENTION_WORKLOAD_RANK[a.status] - ATTENTION_WORKLOAD_RANK[b.status]);
}

/** Total workloads needing attention; counts cover the cluster before list truncation. */
export function attentionWorkloadCount(counts: Record<string, number>): number {
  return Object.keys(ATTENTION_WORKLOAD_RANK).reduce((sum, status) => sum + (counts[status] ?? 0), 0);
}

/** The one-line verdict a cluster card or detail header shows. */
export function clusterHealth(ov: ClusterOverview | undefined, error?: string | null): ClusterHealth {
  const empty = { problems: 0, degraded: 0, advancing: 0, warnings: 0, partialErrors: 0 };
  if (error) return { tone: "err", label: "Unreachable", ...empty };
  if (!ov) return { tone: "idle", label: "Loading…", ...empty };
  const problems = ov.problemsTotal ?? ov.problems.length;
  const counts = workloadStatusCounts(ov);
  const degraded = (counts.degraded ?? 0) + (counts.failed ?? 0);
  const advancing = (counts.progressing ?? 0) + (counts.paused ?? 0);
  const warnings = ov.warnings.length;
  const partialErrors = Object.keys(ov.errors ?? {}).length;
  if (partialErrors > 0 || degraded > 0 || problems > 0) {
    const bits: string[] = [];
    if (problems > 0) bits.push(`${problems} pod${problems === 1 ? "" : "s"}`);
    if (degraded > 0) bits.push(`${degraded} workload${degraded === 1 ? "" : "s"}`);
    if (partialErrors > 0) bits.push("partial data");
    return { tone: "err", label: bits.join(", ") || "Attention", problems, degraded, advancing, warnings, partialErrors };
  }
  if (advancing > 0 || warnings > 0) {
    const bits: string[] = [];
    if (advancing > 0) bits.push(`${advancing} rolling out`);
    if (warnings > 0) bits.push(`${warnings} warning${warnings === 1 ? "" : "s"}`);
    return { tone: "warn", label: bits.join(", "), problems, degraded, advancing, warnings, partialErrors };
  }
  return { tone: "ok", label: "Healthy", problems, degraded, advancing, warnings, partialErrors };
}

export type FleetSummary = {
  clusters: number;
  accessible: number;
  teleport: number;
  kubeconfig: number;
  loaded: number;
  failed: number;
  nodes: number;
  nodesReady: number;
  pods: number;
  podsRunning: number;
  problems: number;
  warnings: number;
  degradedWorkloads: number;
};

/** Totals across every reachable cluster for the page's strip above the cards. */
export function fleetSummary(
  clusters: ClusterInfo[],
  overviews: Record<string, ClusterOverview | undefined>,
  errors: Record<string, string | undefined>,
): FleetSummary {
  const out: FleetSummary = {
    clusters: clusters.length,
    accessible: 0,
    teleport: 0,
    kubeconfig: 0,
    loaded: 0,
    failed: 0,
    nodes: 0,
    nodesReady: 0,
    pods: 0,
    podsRunning: 0,
    problems: 0,
    warnings: 0,
    degradedWorkloads: 0,
  };
  for (const c of clusters) {
    if (c.source === "teleport") out.teleport++;
    else out.kubeconfig++;
    if (!c.accessible) continue;
    out.accessible++;
    const ov = overviews[c.name];
    if (!ov) {
      if (errors[c.name]) out.failed++;
      continue;
    }
    out.loaded++;
    out.nodes += ov.nodes.total;
    out.nodesReady += ov.nodes.ready;
    out.pods += ov.pods.total;
    out.podsRunning += ov.pods.running;
    out.problems += ov.problemsTotal ?? ov.problems.length;
    out.warnings += ov.warnings.length;
    const counts = workloadStatusCounts(ov);
    out.degradedWorkloads += (counts.degraded ?? 0) + (counts.failed ?? 0);
  }
  return out;
}
