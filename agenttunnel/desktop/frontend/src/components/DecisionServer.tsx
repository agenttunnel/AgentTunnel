// The served decision model: a card that deploys d1 under Docker (or a local
// llama-server), says where it is, and tails its output. The log is polled only
// while it is open, and the daemon resends it only when something was written.

import { useEffect, useRef, useState } from "react";
import type {
  AutopilotRuntime,
  AutopilotServeStatus,
  AutopilotView,
} from "../lib/appTypes";
import type { Rpc } from "../lib/rpc";

const STATE_LABEL: Record<AutopilotServeStatus["state"], string> = {
  stopped: "Stopped",
  starting: "Starting",
  running: "Running",
  failed: "Failed",
};

// While starting, the download and load print often; once up it is quiet.
const POLL_STARTING_MS = 1000;
const POLL_IDLE_MS = 3000;

function port(endpoint: string): string {
  try {
    return new URL(endpoint).port || "8080";
  } catch {
    return "8080";
  }
}

export function DecisionServer({
  rpc,
  draft,
  serving,
  apply,
}: {
  rpc: Rpc | null;
  draft: AutopilotView;
  serving?: AutopilotServeStatus;
  /** Saves serve and runtime; the daemon starts or stops the model to match. */
  apply: (serve: boolean, runtime: AutopilotRuntime) => Promise<void>;
}) {
  const state = draft.serve ? (serving?.state ?? "starting") : "stopped";
  const runtime: AutopilotRuntime =
    serving?.runtime ?? draft.runtime ?? "local";
  const [busy, setBusy] = useState(false);
  const [showLogs, setShowLogs] = useState(draft.serve);
  const [logs, setLogs] = useState("");
  const logRef = useRef<HTMLPreElement>(null);

  useEffect(() => {
    if (!showLogs || !rpc) return;
    let seq = 0;
    let timer: ReturnType<typeof setTimeout> | undefined;
    let live = true;
    const tick = async () => {
      try {
        const r = await rpc.call<{ seq: number; logs?: string }>(
          "autopilot.logs",
          { since: seq },
        );
        if (!live) return;
        if (r.seq !== seq) {
          seq = r.seq;
          const el = logRef.current;
          const atBottom =
            !el || el.scrollHeight - el.scrollTop - el.clientHeight < 24;
          setLogs(r.logs ?? "");
          if (atBottom)
            requestAnimationFrame(() => el && (el.scrollTop = el.scrollHeight));
        }
      } catch {
        // A daemon that predates the log leaves the panel empty.
      }
      if (live)
        timer = setTimeout(
          tick,
          state === "starting" ? POLL_STARTING_MS : POLL_IDLE_MS,
        );
    };
    void tick();
    return () => {
      live = false;
      clearTimeout(timer);
    };
  }, [rpc, showLogs, state]);

  const run = async (serve: boolean, next: AutopilotRuntime) => {
    setBusy(true);
    if (serve) setShowLogs(true);
    try {
      await apply(serve, next);
    } finally {
      setBusy(false);
    }
  };

  const where = runtime === "docker" ? "Docker" : "local llama.cpp";
  return (
    <div className="ap-serve" data-state={state}>
      <div className="ap-serve-head">
        <span className="ap-serve-icon" aria-hidden>
          <svg
            viewBox="0 0 24 24"
            width="18"
            height="18"
            fill="none"
            stroke="currentColor"
            strokeWidth="1.6"
            strokeLinejoin="round"
          >
            <path d="M12 2.8 20 7.2v9.6l-8 4.4-8-4.4V7.2z" />
            <path d="M4 7.2 12 11.6l8-4.4M12 11.6v9.6" />
          </svg>
        </span>
        <div className="ap-serve-title">
          <strong>Decision model</strong>
          <span>
            d1 2B · Q4_K_M · 127.0.0.1:{port(draft.endpoint)}
            {draft.serve ? ` · ${where}` : ""}
          </span>
        </div>
        <span className="ap-serve-pill" data-state={state}>
          <i />
          {STATE_LABEL[state]}
        </span>
      </div>

      {state === "stopped" && (
        <p className="ap-serve-note">
          Deploy runs llama.cpp's server image in Docker on this machine. The
          first deploy downloads the image and about 1.3 GB of model; later ones
          are ready in seconds.
        </p>
      )}
      {state === "starting" && (
        <p className="ap-serve-note">
          Pulling and loading the model. The first start takes a few minutes.
        </p>
      )}
      {state === "failed" && serving?.error && (
        <p className="ap-serve-note warn">{serving.error}</p>
      )}

      <div className="ap-serve-actions">
        {!draft.serve ? (
          <>
            <button
              className="primary ap-deploy"
              disabled={busy || !rpc}
              onClick={() => void run(true, "docker")}
            >
              <svg
                viewBox="0 0 24 24"
                width="15"
                height="15"
                fill="none"
                stroke="currentColor"
                strokeWidth="2"
                strokeLinecap="round"
                strokeLinejoin="round"
                aria-hidden
              >
                <path d="M12 3v12M7 10l5 5 5-5M5 21h14" />
              </svg>
              Deploy with Docker
            </button>
            <button
              className="ghost"
              disabled={busy || !rpc}
              onClick={() => void run(true, "local")}
            >
              Use local llama-server instead
            </button>
          </>
        ) : (
          <>
            {state === "failed" && (
              <button
                className="primary"
                disabled={busy}
                onClick={() => void run(true, runtime)}
              >
                Retry
              </button>
            )}
            <button
              className="ap-stop"
              disabled={busy}
              onClick={() => void run(false, runtime)}
            >
              Stop
            </button>
          </>
        )}
        <button
          className="ghost ap-logs-toggle"
          onClick={() => setShowLogs((v) => !v)}
          aria-expanded={showLogs}
        >
          {showLogs ? "Hide logs" : "Show logs"}
        </button>
      </div>

      {showLogs && (
        <pre
          className="ap-logs"
          ref={logRef}
          aria-label="Decision model logs"
          tabIndex={0}
        >
          {logs || "No output yet."}
        </pre>
      )}
    </div>
  );
}
