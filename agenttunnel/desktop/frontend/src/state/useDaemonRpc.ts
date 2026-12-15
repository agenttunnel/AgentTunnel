import { useCallback, useEffect, useRef, useState } from "react";
import { openDaemonSession, type DaemonSession, type DaemonSessionOptions } from "../lib/daemonSession";
import { Rpc, discover, rediscover } from "../lib/rpc";

/** connecting: no socket yet. offline: an attempt failed and retries run.
 * reconnecting: an open socket dropped. */
export type DaemonStatus = "connecting" | "online" | "reconnecting" | "offline";

export type DaemonRpcOptions = Omit<DaemonSessionOptions<Rpc>, "discover" | "newRpc" | "onConnection">;

/**
 * useDaemonRpc connects once per mount to the daemon. Callbacks are read
 * through a ref, so passing new ones never reconnects; retryOnWake is read
 * once. rpc and rpcRef are set only once the socket is open (calls on a
 * connecting socket reject), and cleared on unmount.
 */
export function useDaemonRpc(options: DaemonRpcOptions = {}) {
  const opts = useRef(options);
  opts.current = options;
  const rpcRef = useRef<Rpc | null>(null);
  const session = useRef<DaemonSession<Rpc> | null>(null);
  const [rpc, setRpc] = useState<Rpc | null>(null);
  const [status, setStatus] = useState<DaemonStatus>("connecting");

  useEffect(() => {
    const s = openDaemonSession<Rpc>({
      discover,
      newRpc: (conn) => new Rpc(conn, rediscover),
      retryOnWake: opts.current.retryOnWake,
      onError: (e) => {
        setStatus("offline");
        opts.current.onError?.(e);
      },
      onReady: (r, conn) => {
        rpcRef.current = r;
        setRpc(r);
        setStatus("online");
        opts.current.onReady?.(r, conn);
      },
      onStatus: (st) => {
        setStatus(st === "online" ? "online" : "reconnecting");
        opts.current.onStatus?.(st);
      },
      onReconnect: () => opts.current.onReconnect?.(),
      onNotification: (n) => opts.current.onNotification?.(n),
      onAppOpen: (p) => opts.current.onAppOpen?.(p),
      onLauncher: () => opts.current.onLauncher?.(),
    });
    session.current = s;
    return () => {
      s.close();
      session.current = null;
      rpcRef.current = null;
    };
  }, []);

  const retryNow = useCallback(() => session.current?.retryNow(), []);
  return { rpc, rpcRef, status, retryNow };
}
