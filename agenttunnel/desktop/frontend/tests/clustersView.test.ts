// Component test for the Clusters page layout: the detail header carries the
// cluster health and actions as its own grid regions, overview leads with
// paired attention sections, and the resources toolbar groups filters and actions.
import { afterAll, beforeAll, expect, test } from "bun:test";
import { JSDOM } from "jsdom";
import type { Rpc } from "../src/lib/rpc";

const target = globalThis as Record<string, unknown>;
const replaced = new Map<string, PropertyDescriptor | undefined>();
let win: any;

beforeAll(() => {
  win = new JSDOM("<!doctype html><html><body></body></html>", { url: "http://localhost/" }).window as any;
  replaced.set("window", Object.getOwnPropertyDescriptor(target, "window"));
  replaced.set("document", Object.getOwnPropertyDescriptor(target, "document"));
  for (const key of Object.getOwnPropertyNames(win)) {
    if (key === "window" || key === "document") continue;
    if (key in target) continue;
    replaced.set(key, undefined);
    Object.defineProperty(target, key, { configurable: true, writable: true, value: win[key] });
  }
  target.window = win;
  target.document = win.document;
});

afterAll(() => {
  for (const key of replaced.keys()) delete target[key];
  for (const [key, desc] of replaced) if (desc) Object.defineProperty(target, key, desc);
});

type Call = { method: string; params: Record<string, any> };

function fakeRpc(handle: (method: string, params: Record<string, any>) => unknown) {
  const calls: Call[] = [];
  const rpc = {
    call: async (method: string, params: Record<string, any>) => {
      calls.push({ method, params });
      return handle(method, params);
    },
    onReconnect: () => () => {},
  } as unknown as Rpc;
  return { rpc, calls };
}

async function settle() {
  for (let i = 0; i < 20; i++) await Promise.resolve();
}

const inventory = {
  teleport: {
    available: true,
    loggedIn: true,
    user: "dev",
    proxy: "sim.local",
    cluster: "simulated",
    syncedAt: "2026-12-21T00:00:00Z",
  },
  clusters: [
    {
      name: "dev-cluster",
      source: "teleport",
      teleportCluster: "simulated",
      proxy: "sim.local:443",
      context: "dev-cluster",
      server: "https://dev-cluster.simulated.local:6443",
      current: true,
      selected: true,
      accessible: true,
      labels: { env: "dev", region: "local", simulated: "true" },
    },
  ],
  fetchedAt: "2026-12-21T00:00:00Z",
};

const overview = {
  cluster: "dev-cluster",
  source: "teleport",
  teleportCluster: "simulated",
  proxy: "sim.local:443",
  server: "https://dev-cluster.simulated.local:6443",
  version: "v1.31.4",
  fetchedAt: "2026-12-21T00:00:00Z",
  namespaces: [{ name: "prod", status: "Active", pods: 6, workloads: 3, issues: 2 }],
  nodes: { total: 4, ready: 3, notReady: 1 },
  nodeList: [
    {
      name: "dev-node-1",
      ready: true,
      roles: ["control-plane"],
      version: "v1.31.4",
      cpu: "4",
      memory: "16Gi",
      ip: "10.0.0.11",
      createdAt: "2026-11-21T01:19:57Z",
    },
  ],
  pods: { total: 9, running: 7, pending: 1, failed: 0, succeeded: 1, unknown: 0, restarts: 7 },
  workloads: [
    { kind: "Deployment", namespace: "prod", name: "api", ready: 2, desired: 3, status: "progressing" },
    { kind: "Deployment", namespace: "prod", name: "worker", ready: 0, desired: 2, status: "degraded" },
  ],
  workloadsTotal: 6,
  services: 2,
  ingresses: 1,
  warnings: [
    {
      namespace: "prod",
      kind: "Pod",
      name: "api-2",
      reason: "BackOff",
      message: "Back-off restarting failed container",
      count: 4,
      lastSeen: "2026-12-21T00:00:00Z",
    },
  ],
  problems: [{ namespace: "prod", name: "api-2", phase: "Running", reason: "CrashLoopBackOff", restarts: 4, node: "dev-node-2" }],
  problemsTotal: 1,
};

const podList = {
  cluster: "dev-cluster",
  resource: "pods",
  allNamespaces: true,
  rows: [
    {
      kind: "Pod",
      name: "api-2",
      namespace: "prod",
      status: "CrashLoopBackOff",
      tone: "err",
      detail: "Running · 4 restarts",
      createdAt: "2026-12-21T00:00:00Z",
    },
  ],
  total: 1,
};

async function mountClusters(rpc: Rpc) {
  const react = await import("react");
  const { createRoot } = await import("react-dom/client");
  const { ClustersPage } = await import("../src/components/ClustersPage");
  target.IS_REACT_ACT_ENVIRONMENT = true;
  const host = document.createElement("div");
  document.body.appendChild(host);
  const root = createRoot(host);
  const act = react.act;
  const click = (el: Element | null) => {
    if (!el) throw new Error("missing element to click");
    el.dispatchEvent(new win.MouseEvent("click", { bubbles: true }));
  };
  await act(async () => {
    root.render(
      react.createElement(ClustersPage, {
        rpc,
        threads: [],
        onStartThread: () => {},
        onNewThreadDraft: () => {},
        onAttachContext: () => {},
      }),
    );
    await settle();
  });
  const openCluster = async () => {
    await act(async () => {
      click(host.querySelector(".k8s-side-row"));
      await settle();
    });
  };
  const close = async () => {
    await act(async () => {
      root.unmount();
    });
    host.remove();
  };
  return { host, act, click, openCluster, close };
}

test("cluster detail header and overview pair information for scanning", async () => {
  const { rpc, calls } = fakeRpc((method) => {
    if (method === "cluster.list") return inventory;
    if (method === "cluster.overview") return overview;
    if (method === "cluster.resources") return podList;
    throw new Error(`unexpected call ${method}`);
  });

  const view = await mountClusters(rpc);
  const { host, act, click } = view;
  await view.openCluster();

  const head = host.querySelector(".k8s-detail-head");
  expect(head).not.toBeNull();
  expect(head!.querySelector(".k8s-title-row")?.textContent).toContain("dev-cluster");
  expect(head!.querySelector(".k8s-title-row .k8s-tone")?.textContent).toBe("1 pod, 1 workload");
  expect(head!.querySelectorAll(".k8s-detail-actions button").length).toBe(2);
  expect(head!.querySelector(".k8s-meta")?.textContent).toContain("env=dev");
  expect(head!.querySelector(".k8s-ask")).not.toBeNull();
  // The rail owns "All clusters"; the detail header no longer repeats a back button.
  expect(host.querySelector(".k8s-back")).toBeNull();

  const body = host.querySelector(".k8s-tab-body")!;
  expect(body.querySelectorAll(".k8s-stats .k8s-stat").length).toBe(6);
  const headings = [...body.querySelectorAll(".k8s-section-head h4")].map((h) => h.textContent);
  expect(headings).toEqual([
    "Workloads needing attention",
    "Unhealthy pods (1)",
    "Nodes",
    "Namespaces",
    "Recent warning events",
  ]);
  expect([...body.querySelectorAll(".k8s-section-head button")].map((b) => b.textContent)).toEqual([
    "Resources →",
    "All pods →",
    "All nodes →",
    "All namespaces →",
    "All events →",
  ]);
  const grids = body.querySelectorAll(".k8s-overview-grid");
  expect(grids.length).toBe(2);
  expect(grids[0].querySelectorAll(".k8s-section").length).toBe(2);
  expect(grids[1].querySelectorAll(".k8s-section").length).toBe(2);

  // Resources keeps filters and actions together and loads the resource list.
  await act(async () => {
    const resourcesTab = [...host.querySelectorAll('[role="tab"]')].find((el) => el.textContent === "Resources");
    click(resourcesTab ?? null);
    await settle();
  });
  const toolbar = host.querySelector(".k8s-explorer-toolbar")!;
  expect(toolbar.querySelector(".k8s-explorer-filters .k8s-kind-select")).not.toBeNull();
  expect(toolbar.querySelector(".k8s-explorer-actions")?.textContent).toContain("Send list to thread");
  expect(calls.some((c) => c.method === "cluster.resources" && c.params.resource === "pods")).toBe(true);
  expect(host.querySelector(".k8s-explorer .k8s-table")?.textContent).toContain("api-2");

  await view.close();
});

test("attention works sort by severity, cap overflow, and count pre-truncation totals", async () => {
  const progressing = Array.from({ length: 9 }, (_, i) => ({
    kind: "Deployment",
    namespace: "prod",
    name: `progress-${i + 1}`,
    ready: 0,
    desired: 1,
    status: "progressing",
  }));
  const overflowOverview = {
    ...overview,
    workloads: [
      ...progressing,
      { kind: "Deployment", namespace: "prod", name: "degraded-a", ready: 0, desired: 2, status: "degraded" },
      { kind: "Deployment", namespace: "prod", name: "failed-a", ready: 0, desired: 1, status: "failed" },
    ],
    workloadsTotal: 117,
    workloadCounts: { failed: 2, degraded: 3, progressing: 10, paused: 2, healthy: 100 },
    workloadsTruncated: true,
    problems: Array.from({ length: 11 }, (_, i) => ({
      namespace: "prod",
      name: `api-${i + 1}`,
      phase: "Running",
      reason: "CrashLoopBackOff",
      restarts: i + 1,
    })),
    problemsTotal: 20,
    warnings: Array.from({ length: 12 }, (_, i) => ({
      namespace: "prod",
      kind: "Pod",
      name: `api-${i + 1}`,
      reason: "BackOff",
      message: `restarting container ${i + 1}`,
      lastSeen: "2026-12-21T00:00:00Z",
    })),
  };
  const { rpc } = fakeRpc((method) => {
    if (method === "cluster.list") return inventory;
    if (method === "cluster.overview") return overflowOverview;
    throw new Error(`unexpected call ${method}`);
  });

  const view = await mountClusters(rpc);
  await view.openCluster();

  const body = view.host.querySelector(".k8s-tab-body")!;
  const grids = body.querySelectorAll(".k8s-overview-grid");
  const [attentionSection, problemsSection] = [...grids[0].querySelectorAll(".k8s-section")];

  const attentionRows = [...attentionSection.querySelectorAll("tbody tr")];
  expect(attentionRows.length).toBe(8);
  expect(attentionRows[0].textContent).toContain("failed-a");
  expect(attentionRows[0].textContent).toContain("failed");
  expect(attentionRows[1].textContent).toContain("degraded-a");
  expect(attentionRows[1].textContent).toContain("degraded");
  expect(attentionSection.textContent).toContain("Resources →");
  expect(attentionSection.textContent).toContain("9 more — open Resources and pick a workload kind to see them.");

  expect(problemsSection.querySelector("h4")?.textContent).toBe("Unhealthy pods (11 of 20)");
  expect(problemsSection.querySelectorAll("li").length).toBe(8);
  expect(problemsSection.textContent).toContain("… and 12 more — open All pods to see them.");

  const warningsSection = grids[1].querySelectorAll(".k8s-section")[1];
  expect(warningsSection.querySelectorAll("li").length).toBe(8);
  expect(warningsSection.textContent).toContain("Showing the first 8 — open All events to see more.");

  await view.close();
});

test("an inaccessible cluster shows the unavailable panel without actions, ask form, or tabs", async () => {
  const unavailable = {
    ...inventory,
    clusters: [
      {
        ...inventory.clusters[0],
        accessible: false,
        hint: "No kubeconfig context for dev-cluster.",
      },
    ],
  };
  const { rpc, calls } = fakeRpc((method) => {
    if (method === "cluster.list") return unavailable;
    throw new Error(`unexpected call ${method}`);
  });

  const view = await mountClusters(rpc);
  await view.openCluster();

  const host = view.host;
  expect(host.querySelector(".k8s-unavailable")?.textContent).toContain("No kubeconfig context for dev-cluster.");
  expect(host.querySelector(".k8s-detail-head .k8s-title-row")?.textContent).toContain("dev-cluster");
  expect(host.querySelector(".k8s-title-row .k8s-tone")).toBeNull();
  expect(host.querySelector(".k8s-detail-actions")).toBeNull();
  expect(host.querySelector(".k8s-ask")).toBeNull();
  expect(host.querySelector(".k8s-tabs")).toBeNull();
  expect(calls.some((c) => c.method === "cluster.overview")).toBe(false);

  await view.close();
});
