import type { ThreadSummary } from "../lib/appTypes";
import { workflowOf } from "../lib/threads";

/** The way back from a stage thread, or any of its subthreads, to the thread
 * that shows the workflow run. Renders nothing outside a workflow. */
export function WorkflowLink({
  threads,
  threadId,
  onOpenThread,
}: {
  threads: ThreadSummary[];
  threadId: string;
  onOpenThread: (id: string) => void;
}) {
  const byId = new Map(threads.map((t) => [t.id, t]));
  const self = byId.get(threadId);
  const host = self && workflowOf(self, byId);
  if (!host) return null;
  return (
    <nav className="workflow-link" aria-label="Workflow">
      <button type="button" className="ghost sm" title={`Back to the workflow: ${host.title}`} onClick={() => onOpenThread(host.id)}>
        <span aria-hidden="true">←</span>
        <span className="workflow-chip">Workflow</span>
        <span className="workflow-link-title">{host.title}</span>
      </button>
    </nav>
  );
}
