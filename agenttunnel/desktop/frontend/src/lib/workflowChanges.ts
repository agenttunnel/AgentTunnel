import type { Rpc } from "./rpc";

/** RELOAD_DEBOUNCE_MS coalesces a burst of change notices into one reload. */
export const RELOAD_DEBOUNCE_MS = 120;

/** onWorkflowChange calls onChange, debounced, for every workflow.changed notice about runId, or for all runs when runId is null. Returns the unsubscribe. */
export function onWorkflowChange(rpc: Rpc, runId: string | null, onChange: () => void): () => void {
  let timer: number | undefined;
  const off = rpc.onNotification(({ method, params }) => {
    if (method !== "workflow.changed") return;
    if (runId !== null && (params as { runId?: string } | null)?.runId !== runId) return;
    window.clearTimeout(timer);
    timer = window.setTimeout(onChange, RELOAD_DEBOUNCE_MS);
  });
  return () => {
    off();
    window.clearTimeout(timer);
  };
}
