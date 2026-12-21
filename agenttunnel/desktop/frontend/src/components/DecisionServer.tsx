// The served decision model: a card that picks a d1 model, deploys it under
// Docker, Podman or a local llama-server, says where it is, and tails its
// output. The log is polled only while it is open, and the daemon resends it
// only when something was written.

import { useEffect, useRef, useState } from "react";
import type {
  AutopilotDecisionModelView,
  AutopilotRuntime,
  AutopilotServeStatus,
  AutopilotView,
} from "../lib/appTypes";
import type { Rpc } from "../lib/rpc";
import {
  decisionModelSelection,
  deployServeModel,
  pickServeModel,
} from "../lib/decisionModel";
import { Dropdown } from "./Dropdown";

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
  models,
  apply,
}: {
  rpc: Rpc | null;
  draft: AutopilotView;
  serving?: AutopilotServeStatus;
  /** The decision models the daemon can serve, from settings.get. */
  models: AutopilotDecisionModelView[];
  /** Saves a change; the daemon starts, stops or restarts the model to match. */
  apply: (
    patch: Partial<
      Pick<AutopilotView, "serve" | "runtime" | "serveModel" | "decisionModel">
    >,
  ) => Promise<void>;
}) {
  const state = draft.serve ? (serving?.state ?? "starting") : "stopped";
  const runtime: AutopilotRuntime =
    serving?.runtime ?? draft.runtime ?? "local";
  const {
    selected: selectedModel,
    options: modelOptions,
    label: modelLabel,
  } = decisionModelSelection(models, draft.serveModel ?? "");
  const deployPatch = deployServeModel(models, draft.serveModel ?? "");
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

  const save = async (
    patch: Partial<
      Pick<AutopilotView, "serve" | "runtime" | "serveModel" | "decisionModel">
    >,
  ) => {
    setBusy(true);
    if (patch.serve) setShowLogs(true);
    try {
      await apply(patch);
    } finally {
      setBusy(false);
    }
  };

  const where =
    runtime === "docker"
      ? "Docker"
      : runtime === "podman"
        ? "Podman"
        : "local llama.cpp";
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
            {modelLabel} · 127.0.0.1:{port(draft.endpoint)}
            {draft.serve ? ` · ${where}` : ""}
          </span>
        </div>
        <span className="ap-serve-pill" data-state={state}>
          <i />
          {STATE_LABEL[state]}
        </span>
      </div>

      {models.length > 0 && (
        <>
          <div className="ap-serve-model">
            <span>Model</span>
            <Dropdown
              value={selectedModel?.spec ?? draft.serveModel ?? ""}
              options={modelOptions}
              disabled={busy || !rpc}
              onChange={(spec) => {
                void save(pickServeModel(models, spec, draft.serve));
              }}
            />
          </div>
          {selectedModel?.note && (
            <p className="ap-serve-note">{selectedModel.note}</p>
          )}
        </>
      )}

      {state === "stopped" && (
        <p className="ap-serve-note">
          Deploy runs llama.cpp's server image in Docker or Podman on this
          machine. The first start with a model downloads it; later starts are
          ready in seconds.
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
              onClick={() => void save({ serve: true, runtime: "docker", ...deployPatch })}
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
              onClick={() => void save({ serve: true, runtime: "podman", ...deployPatch })}
            >
              Deploy with Podman
            </button>
            <button
              className="ghost"
              disabled={busy || !rpc}
              onClick={() => void save({ serve: true, runtime: "local", ...deployPatch })}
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
                onClick={() => void save({ serve: true, runtime })}
              >
                Retry
              </button>
            )}
            <button
              className="ap-stop"
              disabled={busy}
              onClick={() => void save({ serve: false, runtime })}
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
