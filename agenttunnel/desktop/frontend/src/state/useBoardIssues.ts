import { useCallback, useEffect, useMemo, useState } from "react";
import type { Rpc } from "../lib/rpc";
import type { ThreadSummary, ThreadView } from "../lib/appTypes";
import { GENERAL_ID, placeOf } from "../lib/threads";
import type { BoardIssue, BoardIssues } from "../components/ThreadBoard";

/** The board's GitLab issue column: the project's assigned issues, and the drafts being made from them. */
export function useBoardIssues({
  threadView,
  threads,
  projectId,
  rpcRef,
  setError,
  reloadBoardThreads,
}: {
  threadView: ThreadView;
  threads: ThreadSummary[];
  projectId: string | null;
  rpcRef: { readonly current: Rpc | null };
  setError: (message: string | null, thread: string | null) => void;
  reloadBoardThreads: () => Promise<unknown>;
}) {
  // GitLab issues assigned to the user, read when the board opens or the project
  // changes. Tagged with their project so a late reply cannot show on another.
  const [boardIssues, setBoardIssues] = useState<(BoardIssues & { projectId: string }) | null>(null);
  const [issuesLoading, setIssuesLoading] = useState(false);
  // Issue web URLs being turned into drafts: hidden from the column until done.
  const [issuesPending, setIssuesPending] = useState<string[]>([]);
  const loadIssues = useCallback(() => {
    const rpc = rpcRef.current;
    if (!rpc || !projectId || projectId === GENERAL_ID) return;
    const pid = projectId;
    setIssuesLoading(true);
    rpc
      .call<BoardIssues>("issues.list", { projectId: pid })
      .then((r) => setBoardIssues({ ...r, projectId: pid }))
      .catch((e) =>
        setBoardIssues({
          projectId: pid,
          status: "error",
          message: e instanceof Error ? e.message : String(e),
          issues: [],
        }),
      )
      .finally(() => setIssuesLoading(false));
  }, [projectId]);
  useEffect(() => {
    if (threadView === "board") loadIssues();
  }, [threadView, loadIssues]);
  // An issue already linked to a thread in this project is not offered again.
  const boardIssueList = useMemo<BoardIssues | null>(() => {
    if (!boardIssues || boardIssues.projectId !== projectId) return null;
    const taken = new Set<string>(issuesPending);
    for (const t of threads) if (placeOf(t) === projectId && t.issue) taken.add(t.issue.url);
    return { ...boardIssues, issues: boardIssues.issues.filter((i) => !taken.has(i.webUrl)) };
  }, [boardIssues, issuesPending, threads, projectId]);
  const dropIssue = (issue: BoardIssue) => {
    const rpc = rpcRef.current;
    if (!rpc || !projectId) return;
    const url = issue.webUrl;
    if (issuesPending.includes(url)) return;
    setIssuesPending((prev) => [...prev, url]);
    rpc
      .call<{ threadId: string }>("thread.create", {
        projectId,
        draft: true,
        title: issue.title,
        description: issue.description,
        issue: { provider: "gitlab", iid: issue.iid, title: issue.title, url },
      })
      .catch((e) => setError(e instanceof Error ? e.message : String(e), null))
      .finally(() => {
        reloadBoardThreads().catch(() => undefined);
        setIssuesPending((prev) => prev.filter((u) => u !== url));
      });
  };
  return { issuesLoading, boardIssueList, dropIssue, loadIssues };
}
