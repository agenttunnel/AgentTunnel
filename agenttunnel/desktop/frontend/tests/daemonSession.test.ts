// The shared daemon connection lifecycle, driven with a fake discover and client.
// Run with: npm test (bun test tests).
import { expect, test } from "bun:test";
import { openDaemonSession, type DaemonRpc, type DaemonSessionOptions } from "../src/lib/daemonSession";
import type { AppOpenHandler, Conn, NotificationHandler, RpcStatus } from "../src/lib/rpc";

function deferred<T>() {
  let resolve!: (v: T) => void;
  let reject!: (e: unknown) => void;
  const promise = new Promise<T>((res, rej) => {
    resolve = res;
    reject = rej;
  });
  return { promise, resolve, reject };
}

const CONN: Conn = { wsUrl: "ws://127.0.0.1:1/ws", httpUrl: "http://127.0.0.1:1", token: "t" };

class FakeRpc implements DaemonRpc {
  log: string[] = [];
  opened = deferred<void>();
  onFailed?: (e: Error) => void;
  retries = 0;
  closed = false;
  wakeOff = false;
  status = new Set<(s: RpcStatus) => void>();
  reconnect = new Set<() => void>();
  notification = new Set<NotificationHandler>();
  appOpen = new Set<AppOpenHandler>();
  launcher = new Set<() => void>();
  constructor(public conn: Conn | null) {}
  get connection() {
    return this.conn as Conn;
  }
  connect(onFailed?: (e: Error) => void) {
    this.log.push("connect");
    this.onFailed = onFailed;
    return this.opened.promise;
  }
  close() {
    this.closed = true;
  }
  retryNow() {
    this.retries++;
  }
  private sub<H>(name: string, set: Set<H>, h: H) {
    this.log.push(name);
    set.add(h);
    return () => {
      set.delete(h);
    };
  }
  onStatus = (h: (s: RpcStatus) => void) => this.sub("status", this.status, h);
  onReconnect = (h: () => void) => this.sub("reconnect", this.reconnect, h);
  onNotification = (h: NotificationHandler) => this.sub("notification", this.notification, h);
  onAppOpen = (h: AppOpenHandler) => this.sub("appOpen", this.appOpen, h);
  onLauncher = (h: () => void) => this.sub("launcher", this.launcher, h);
  retryOnWake() {
    this.log.push("wake");
    return () => {
      this.wakeOff = true;
    };
  }
}

/** A session over a controllable discover; `ready` settles on onReady. */
function harness(extra: Partial<DaemonSessionOptions<FakeRpc>> = {}) {
  const found = deferred<Conn>();
  const built: FakeRpc[] = [];
  const errors: string[] = [];
  const seen: unknown[] = [];
  const ready = deferred<[FakeRpc, Conn]>();
  const connected: FakeRpc[] = [];
  const session = openDaemonSession<FakeRpc>({
    discover: () => found.promise,
    newRpc: (conn) => {
      const r = new FakeRpc(conn);
      built.push(r);
      return r;
    },
    onConnection: (r) => connected.push(r),
    onReady: (r, conn) => ready.resolve([r, conn]),
    onError: (e) => errors.push(e.message),
    onStatus: (s) => seen.push(["status", s]),
    onReconnect: () => seen.push("reconnect"),
    onNotification: (n) => seen.push(["notification", n.method]),
    onAppOpen: (p) => seen.push(["appOpen", p.threadId]),
    onLauncher: () => seen.push("launcher"),
    ...extra,
  });
  return { found, built, errors, seen, ready, connected, session };
}

/** Lets every pending then-callback run. */
const settle = async () => {
  for (let i = 0; i < 10; i++) await Promise.resolve();
};

test("happy path: constructs, wires every listener before connect, then reports ready", async () => {
  const h = harness({ retryOnWake: true });
  expect(h.session.rpc()).toBeNull();
  h.found.resolve(CONN);
  await settle();
  const rpc = h.built[0];
  expect(h.connected).toEqual([rpc]);
  expect(h.session.rpc()).toBe(rpc);
  expect(rpc.log).toEqual(["status", "reconnect", "notification", "appOpen", "launcher", "wake", "connect"]);
  rpc.opened.resolve();
  const [readyRpc, conn] = await h.ready.promise;
  expect(readyRpc).toBe(rpc);
  expect(conn).toBe(CONN);
  expect(h.errors).toEqual([]);
});

test("a failed discovery reports the error and keeps the client retrying without a connection", async () => {
  let readyCalls = 0;
  const h = harness({ onReady: () => readyCalls++ });
  h.found.reject(new Error("/conn replied 502"));
  await settle();
  expect(h.errors).toEqual(["/conn replied 502"]);
  expect(h.built.length).toBe(1);
  expect(h.built[0].conn).toBeNull();
  expect(h.built[0].log.at(-1)).toBe("connect");
  expect(readyCalls).toBe(0);
  h.session.close();
  expect(h.built[0].closed).toBe(true);
});

test("a failed connect attempt reports through onError and never calls onReady", async () => {
  let readyCalls = 0;
  const h = harness({ onReady: () => readyCalls++ });
  h.found.resolve(CONN);
  await settle();
  h.built[0].onFailed?.(new Error("Could not connect to the daemon"));
  expect(h.errors).toEqual(["Could not connect to the daemon"]);
  expect(readyCalls).toBe(0);
});

test("a rejected connect is reported once", async () => {
  let readyCalls = 0;
  const h = harness({ onReady: () => readyCalls++ });
  h.found.resolve(CONN);
  await settle();
  h.built[0].opened.reject(new Error("boom"));
  await settle();
  expect(h.errors).toEqual(["boom"]);
  expect(readyCalls).toBe(0);
});

test("close before discovery resolves never constructs or connects", async () => {
  const h = harness();
  h.session.close();
  h.found.resolve(CONN);
  await settle();
  expect(h.built).toEqual([]);
  expect(h.connected).toEqual([]);
  expect(h.session.rpc()).toBeNull();
});

test("close while connecting never reports ready or errors", async () => {
  let readyCalls = 0;
  const h = harness({ onReady: () => readyCalls++ });
  h.found.resolve(CONN);
  await settle();
  h.session.close();
  h.built[0].onFailed?.(new Error("late"));
  h.built[0].opened.resolve();
  await settle();
  expect(readyCalls).toBe(0);
  expect(h.errors).toEqual([]);
});

test("close after connect closes the client, unsubscribes everything, and is idempotent", async () => {
  const h = harness({ retryOnWake: true });
  h.found.resolve(CONN);
  await settle();
  const rpc = h.built[0];
  rpc.opened.resolve();
  await h.ready.promise;
  h.session.close();
  h.session.close();
  expect(rpc.closed).toBe(true);
  expect(rpc.wakeOff).toBe(true);
  for (const set of [rpc.status, rpc.reconnect, rpc.notification, rpc.appOpen, rpc.launcher]) {
    expect(set.size).toBe(0);
  }
});

test("retryNow is a no-op before the client exists and forwards once it does", async () => {
  const h = harness();
  h.session.retryNow();
  h.found.resolve(CONN);
  await settle();
  h.session.retryNow();
  expect(h.built[0].retries).toBe(1);
});

test("pushes reach the view's handlers and stop after close", async () => {
  const h = harness();
  h.found.resolve(CONN);
  await settle();
  const rpc = h.built[0];
  rpc.opened.resolve();
  await h.ready.promise;
  const push = () => {
    rpc.status.forEach((f) => f("reconnecting"));
    rpc.reconnect.forEach((f) => f());
    rpc.notification.forEach((f) => f({ method: "thread.changed", params: null }));
    rpc.appOpen.forEach((f) => f({ threadId: "t1" }));
    rpc.launcher.forEach((f) => f());
  };
  push();
  expect(h.seen).toEqual([
    ["status", "reconnecting"],
    "reconnect",
    ["notification", "thread.changed"],
    ["appOpen", "t1"],
    "launcher",
  ]);
  h.session.close();
  push();
  expect(h.seen.length).toBe(5);
});

test("a discovery that rejects after close never constructs, connects or reports", async () => {
  const h = harness();
  h.session.close();
  h.found.reject(new Error("/conn replied 502"));
  await settle();
  expect(h.built).toEqual([]);
  expect(h.connected).toEqual([]);
  expect(h.errors).toEqual([]);
  expect(h.session.rpc()).toBeNull();
});

test("close while connecting closes the client and drops every listener", async () => {
  const h = harness({ retryOnWake: true });
  h.found.resolve(CONN);
  await settle();
  const rpc = h.built[0];
  h.session.close();
  expect(rpc.closed).toBe(true);
  expect(rpc.wakeOff).toBe(true);
  for (const set of [rpc.status, rpc.reconnect, rpc.notification, rpc.appOpen, rpc.launcher]) {
    expect(set.size).toBe(0);
  }
});

test("close inside onConnection never connects and leaves no listener", async () => {
  const h = harness({ retryOnWake: true, onConnection: () => h.session.close() });
  h.found.resolve(CONN);
  await settle();
  const rpc = h.built[0];
  expect(rpc.closed).toBe(true);
  expect(rpc.log).toEqual([]);
  expect(h.errors).toEqual([]);
});

test("a throw from onReady is reported as uncaught, not as a connection error", async () => {
  const bug = new Error("view bug");
  const reported: unknown[] = [];
  const original = globalThis.reportError;
  globalThis.reportError = (e) => reported.push(e);
  try {
    const h = harness({
      onReady: () => {
        throw bug;
      },
    });
    h.found.resolve(CONN);
    await settle();
    h.built[0].opened.resolve();
    await settle();
    expect(reported).toEqual([bug]);
    expect(h.errors).toEqual([]);
  } finally {
    globalThis.reportError = original;
  }
});
