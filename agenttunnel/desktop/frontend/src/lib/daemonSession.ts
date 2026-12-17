// One daemon connection lifecycle shared by every view: discover the daemon,
// construct the client, wire listeners, connect, and tear it all down.
// Type-only imports keep this module loadable without a window (bun tests).
import type { AppOpenHandler, Conn, NotificationHandler, RpcStatus } from "./rpc";

/** The slice of Rpc a session drives; Rpc satisfies it structurally. */
export interface DaemonRpc {
  readonly connection: Conn;
  connect(onFailed?: (error: Error) => void): Promise<void>;
  close(): void;
  retryNow(): void;
  onStatus(handler: (s: RpcStatus) => void): () => void;
  onReconnect(handler: () => void): () => void;
  onNotification(handler: NotificationHandler): () => void;
  onAppOpen(handler: AppOpenHandler): () => void;
  onLauncher(handler: () => void): () => void;
  retryOnWake?(): () => void;
}

export type DaemonSessionOptions<R extends DaemonRpc> = {
  discover: () => Promise<Conn>;
  /** Builds the client. `conn` is null when discovery failed: the client's
   * own rediscovery then keeps trying, as a first failed attempt. */
  newRpc: (conn: Conn | null) => R;
  /** The client exists but is not open yet (e.g. so a Retry can reach it). */
  onConnection?: (rpc: R) => void;
  /** The first socket is open; only called while the session is live. A
   * throw here is a view bug: it goes to reportError, not onError. */
  onReady?: (rpc: R, connection: Conn) => void;
  /** A failed discovery or connect attempt; the client keeps retrying. */
  onError?: (error: Error) => void;
  onStatus?: (s: RpcStatus) => void;
  onReconnect?: () => void;
  onNotification?: NotificationHandler;
  onAppOpen?: AppOpenHandler;
  onLauncher?: () => void;
  /** Retry at once when the network returns or the window becomes visible. */
  retryOnWake?: boolean;
};

export type DaemonSession<R extends DaemonRpc> = {
  retryNow(): void;
  close(): void;
  rpc(): R | null;
};

export function openDaemonSession<R extends DaemonRpc>(o: DaemonSessionOptions<R>): DaemonSession<R> {
  let closed = false;
  let rpc: R | null = null;
  const offs: Array<() => void> = [];
  const fail = (e: unknown) => {
    if (!closed) o.onError?.(e instanceof Error ? e : new Error(String(e)));
  };

  const start = async (conn: Conn | null): Promise<R | null> => {
    if (closed) return null;
    const r = o.newRpc(conn);
    rpc = r;
    o.onConnection?.(r);
    if (closed) return null;
    // Every listener is in place before the first socket opens.
    if (o.onStatus) offs.push(r.onStatus(o.onStatus));
    if (o.onReconnect) offs.push(r.onReconnect(o.onReconnect));
    if (o.onNotification) offs.push(r.onNotification(o.onNotification));
    if (o.onAppOpen) offs.push(r.onAppOpen(o.onAppOpen));
    if (o.onLauncher) offs.push(r.onLauncher(o.onLauncher));
    if (o.retryOnWake && r.retryOnWake) offs.push(r.retryOnWake());
    await r.connect(fail);
    return r;
  };

  o.discover()
    .then(start, (e) => {
      fail(e);
      return start(null);
    })
    .then(
      (r) => {
        if (!r || closed) return;
        try {
          o.onReady?.(r, r.connection);
        } catch (e) {
          reportError(e);
        }
      },
      fail,
    );

  return {
    retryNow: () => rpc?.retryNow(),
    rpc: () => rpc,
    close() {
      if (closed) return;
      closed = true;
      offs.splice(0).forEach((off) => off());
      rpc?.close();
    },
  };
}
