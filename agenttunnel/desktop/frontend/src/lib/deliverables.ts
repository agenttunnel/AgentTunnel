/** One markdown file a thread wrote into its checkout (deliverable.list). Path is
 * relative to the checkout root, so markdown.read opens it on the same thread. */
export type Deliverable = {
  projectId: string;
  threadId: string;
  path: string;
  name: string;
  size: number;
  modifiedAt: string;
};

/** The deliverables one thread issued, newest first. */
export type DeliverableGroup = { threadId: string; projectId: string; files: Deliverable[] };

/**
 * groupDeliverables groups newest-first deliverables by the thread that issued
 * them. Groups keep the order their newest file arrived in, so the thread with
 * the latest output leads.
 */
export function groupDeliverables(items: Deliverable[]): DeliverableGroup[] {
  const byThread = new Map<string, DeliverableGroup>();
  for (const item of items) {
    let group = byThread.get(item.threadId);
    if (!group) {
      group = { threadId: item.threadId, projectId: item.projectId, files: [] };
      byThread.set(item.threadId, group);
    }
    group.files.push(item);
  }
  return [...byThread.values()];
}
