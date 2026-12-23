import { describe, expect, test } from "bun:test";
import {
  attentionWorkloadCount,
  attentionWorkloads,
  clusterHealth,
  clusterMatchesQuery,
  fleetSummary,
  filterResourceRows,
  formatAge,
  formatLabels,
  issueTone,
  RESOURCE_KINDS,
  resourceKindInfo,
  workloadTone,
  type ClusterInfo,
  type ClusterOverview,
  type ResourceRow,
  type WorkloadSummary,
} from "../src/lib/clusters";

const cluster = (over: Partial<ClusterInfo> = {}): ClusterInfo => ({
  name: "prod-a",
  source: "teleport",
  accessible: true,
  teleportCluster: "acme",
  proxy: "teleport.example.com:443",
  labels: { env: "prod", region: "us-east" },
  ...over,
});

const overview = (over: Partial<ClusterOverview> = {}): ClusterOverview => ({
  cluster: "prod-a",
  source: "teleport",
  fetchedAt: "2026-12-19T12:00:00Z",
  namespaces: [],
  nodes: { total: 2, ready: 2, notReady: 0 },
  nodeList: [],
  pods: { total: 3, running: 3, pending: 0, failed: 0, succeeded: 0, unknown: 0, restarts: 0 },
  workloads: [],
  services: 1,
  ingresses: 0,
  warnings: [],
  problems: [],
  ...over,
});

describe("labels and search", () => {
  test("labels format sorted", () => {
    expect(formatLabels({ region: "us-east", env: "prod" })).toBe("env=prod, region=us-east");
    expect(formatLabels()).toBe("");
  });

  test("cluster search spans name, teleport metadata and labels", () => {
    const c = cluster();
    expect(clusterMatchesQuery(c, "prod teleport")).toBe(true);
    expect(clusterMatchesQuery(c, "us-east")).toBe(true);
    expect(clusterMatchesQuery(c, "staging")).toBe(false);
    expect(clusterMatchesQuery(c, "")).toBe(true);
  });

  test("resource rows filter by every word", () => {
    const rows: ResourceRow[] = [
      { kind: "Pod", name: "api-1", namespace: "prod", status: "Running", detail: "node node-1" },
      { kind: "Pod", name: "worker-1", namespace: "jobs", status: "Pending", detail: "CrashLoopBackOff" },
    ];
    expect(filterResourceRows(rows, "node-1 api").map((r) => r.name)).toEqual(["api-1"]);
    expect(filterResourceRows(rows, "crash")).toEqual([rows[1]]);
    expect(filterResourceRows(rows, "  ")).toEqual(rows);
  });
});

describe("resource catalog", () => {
  test("known kinds resolve and unknown kinds stay usable", () => {
    expect(resourceKindInfo("pods").namespaced).toBe(true);
    expect(resourceKindInfo("nodes").namespaced).toBe(false);
    expect(resourceKindInfo("widgets.example.com").label).toBe("widgets.example.com");
    expect(RESOURCE_KINDS.some((k) => k.value === "deployments")).toBe(true);
  });
});

describe("health and tones", () => {
  test("loading and unreachable", () => {
    expect(clusterHealth(undefined, "connection refused")).toMatchObject({ tone: "err", label: "Unreachable" });
    expect(clusterHealth(undefined)).toMatchObject({ tone: "idle", label: "Loading…" });
  });

  test("healthy cluster", () => {
    expect(clusterHealth(overview())).toMatchObject({ tone: "ok", label: "Healthy", problems: 0 });
  });

  test("problem pods and degraded workloads need attention", () => {
    const ov = overview({
      problems: [{ namespace: "prod", name: "api-2", phase: "Running", reason: "CrashLoopBackOff", restarts: 4 }],
      workloads: [{ kind: "Deployment", name: "api", namespace: "prod", ready: 1, desired: 2, status: "degraded" }],
      warnings: [{ reason: "BackOff", message: "restarting" }],
    });
    expect(clusterHealth(ov)).toMatchObject({ tone: "err", problems: 1, degraded: 1, label: "1 pod, 1 workload" });
  });

  test("rollouts and warnings are a warning state", () => {
    const ov = overview({
      warnings: [{ reason: "BackOff", message: "x" }, { reason: "Failed", message: "y" }],
      workloads: [{ kind: "Deployment", name: "api", namespace: "prod", ready: 1, desired: 2, status: "progressing" }],
    });
    expect(clusterHealth(ov)).toMatchObject({ tone: "warn", warnings: 2, advancing: 1 });
  });

  test("partial errors count as attention", () => {
    const ov = overview({ errors: { events: "Forbidden" } });
    expect(clusterHealth(ov)).toMatchObject({ tone: "err", partialErrors: 1, label: "partial data" });
  });

  test("workload counts before truncation drive health", () => {
    const ov = overview({
      workloads: [],
      workloadCounts: { degraded: 2, progressing: 1, healthy: 50 },
    });
    expect(clusterHealth(ov)).toMatchObject({ tone: "err", degraded: 2, advancing: 1, label: "2 workloads" });
  });

  test("workload and issue tones", () => {
    expect(workloadTone("healthy")).toBe("ok");
    expect(workloadTone("degraded")).toBe("err");
    expect(workloadTone("progressing")).toBe("warn");
    expect(workloadTone("something")).toBe("");
    expect(issueTone("Pending")).toBe("warn");
    expect(issueTone("CrashLoopBackOff")).toBe("err");
  });
});

describe("fleet summary", () => {
  test("sums reachable clusters and skips failed ones", () => {
    const clusters = [
      cluster({ name: "prod-a" }),
      cluster({ name: "prod-b" }),
      cluster({ name: "prod-c", source: "kubeconfig" }),
      cluster({ name: "prod-d", accessible: false }),
    ];
    const overviews = {
      "prod-a": overview({
        nodes: { total: 2, ready: 1, notReady: 1 },
        pods: { total: 4, running: 3, pending: 1, failed: 0, succeeded: 0, unknown: 0, restarts: 2 },
        problems: [{ namespace: "prod", name: "api", phase: "Running", reason: "CrashLoopBackOff", restarts: 2 }],
        warnings: [{ reason: "BackOff", message: "x" }],
        workloads: [{ kind: "Deployment", name: "api", namespace: "prod", ready: 1, desired: 2, status: "degraded" }],
      }),
      "prod-b": overview({ pods: { total: 2, running: 2, pending: 0, failed: 0, succeeded: 0, unknown: 0, restarts: 0 } }),
    };
    const summary = fleetSummary(clusters, overviews, { "prod-c": "connection refused" });
    expect(summary).toMatchObject({
      clusters: 4,
      accessible: 3,
      teleport: 3,
      kubeconfig: 1,
      loaded: 2,
      failed: 1,
      nodes: 4,
      nodesReady: 3,
      pods: 6,
      podsRunning: 5,
      problems: 1,
      warnings: 1,
      degradedWorkloads: 1,
    });
  });
});

describe("workload attention", () => {
  const workload = (name: string, status: string): WorkloadSummary => ({
    kind: "Deployment",
    namespace: "prod",
    name,
    ready: 0,
    desired: 1,
    status,
  });

  test("sorts failed and degraded ahead of progressing and paused, keeping order within a status", () => {
    const list = [
      workload("progress-a", "progressing"),
      workload("healthy-a", "healthy"),
      workload("paused-a", "paused"),
      workload("degraded-a", "degraded"),
      workload("progress-b", "progressing"),
      workload("failed-a", "failed"),
      workload("degraded-b", "degraded"),
    ];
    expect(attentionWorkloads(list).map((w) => `${w.name}:${w.status}`)).toEqual([
      "failed-a:failed",
      "degraded-a:degraded",
      "degraded-b:degraded",
      "progress-a:progressing",
      "progress-b:progressing",
      "paused-a:paused",
    ]);
  });

  test("counts attention workloads from pre-truncation status counts", () => {
    expect(attentionWorkloadCount({ failed: 1, degraded: 2, progressing: 3, paused: 4, healthy: 50 })).toBe(10);
    expect(attentionWorkloadCount({ healthy: 5 })).toBe(0);
  });
});

describe("formatAge", () => {
  const now = Date.UTC(2026, 11, 19, 12, 0, 0);
  test("ranges", () => {
    expect(formatAge(undefined, now)).toBe("");
    expect(formatAge("not a date", now)).toBe("");
    expect(formatAge("2026-12-19T11:59:30Z", now)).toBe("30s");
    expect(formatAge("2026-12-19T11:45:00Z", now)).toBe("15m");
    expect(formatAge("2026-12-19T09:00:00Z", now)).toBe("3h");
    expect(formatAge("2026-12-16T12:00:00Z", now)).toBe("3d");
    expect(formatAge("2026-10-19T12:00:00Z", now)).toBe("2mo");
    expect(formatAge("2024-12-19T12:00:00Z", now)).toBe("2y");
  });
});
