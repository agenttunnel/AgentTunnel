import { useCallback, useEffect, useMemo, useRef, useState, type KeyboardEvent, type ReactNode } from "react";
import type { ReviewFindingRef, ReviewFixKind, ReviewFixLink, ThreadState, ThreadSummary } from "../lib/appTypes";
import { useEscapeClose } from "../lib/escape";
import { getPref, setPref } from "../lib/prefs";
import { useStreamingLine, type ReplySource } from "../lib/liveLog";
import { openExternal, type Rpc } from "../lib/rpc";
import { requestLabel, requestNumber } from "../lib/reviewBatch";
import {
  fixTask,
  fixTitle,
  parseFindings,
  requestIndexOf,
  reviewSubject,
  stripFindings,
  type Finding,
  type ReviewOf,
  type ReviewRequest,
} from "../lib/reviewFindings";
import { fileStatus, type DiffFileLike, type DiffLike } from "./DiffView";
import { Markdown } from "./Markdown";
import { ReviewDiff } from "./ReviewDiff";

/** The daemon refuses a fifth subthread; the button says so before it comes to that. */
const MAX_SUBTHREADS = 4;
/** How often the desk renews its watch on the review. The daemon drops a watch after 60s without one. */
const REVIEW_BEAT_MS = 20_000;

type Branch = { branch: string; base: string; url: string; clipped: boolean; diff: DiffLike };
/** A PR's diff as the daemon read it, tagged with the request index it was read for. */
type Read = Branch & { index: number };
/** Where a fix runs: a subthread or the pipeline's build share this review's
 * checkout; a new thread has a worktree of its own. */
type FixLink = { threadId: string; kind: ReviewFixKind };
/** Findings set aside on this device. Older builds also kept fix links here,
 * before the daemon recorded them; those are still read. */
type Fixes = Record<string, FixLink | "dismissed">;
type Rail = "findings" | "fixes" | "files";
type Pane = "rail" | "diff" | "chat";
const FIX_LABEL: Record<ReviewFixKind, string> = {
  build: "Fix in build",
  subthread: "Fix in subthread",
  thread: "Fix in new thread",
};
const PANE_LABEL: Record<Pane, string> = { rail: "index", diff: "diff", chat: "reviewer" };

const fixesKey = (threadId: string) => `at.reviewFixes.${threadId}`;

function loadFixes(threadId: string): Fixes {
  try {
    const v = JSON.parse(getPref(fixesKey(threadId)) ?? "{}");
    return v && typeof v === "object" ? (v as Fixes) : {};
  } catch {
    return {};
  }
}

export type ReviewWorkspaceProps = {
  rpc: Rpc;
  thread: ThreadState;
  summary: ThreadSummary | null;
  /** Every thread, to find the fixes this review started. */
  threads: ThreadSummary[];
  /** An agent is working: the review pass or a fix it was asked to make. */
  working: boolean;
  reply: ReplySource | null;
  /** Sends a message to the reviewer, or steers its pass in flight. */
  onSend: (text: string) => void;
  onStop: () => void;
  onOpenThread: (id: string) => void;
  onThreadsChanged: () => void;
  onError: (message: string) => void;
  /** The app's drawer toggle, shown on narrow windows. */
  lead?: ReactNode;
  /** The plan → build → review strip, when this review is a pipeline stage. */
  pipeline?: ReactNode;
};

/**
 * Review mode's own screen. Nothing here is the chat thread: the pull request
 * is the subject, so the diff is the centre, the reviewer's findings are an
 * index to it, and the conversation is a margin beside it. A finding can be
 * handed to a subthread (works in this review's checkout) or to a new thread
 * (its own worktree, cut from the reviewed branch).
 */
export function ReviewWorkspace({
  rpc,
  thread,
  summary,
  threads,
  working,
  reply,
  onSend,
  onStop,
  onOpenThread,
  onThreadsChanged,
  onError,
  lead,
  pipeline,
}: ReviewWorkspaceProps) {
  // The PR on screen, as an index into the review's requests (0 is the first PR).
  const [shownAt, setShown] = useState(0);
  const [loaded, setLoaded] = useState<Read | null>(null);
  const [readError, setReadError] = useState<{ index: number; message: string } | null>(null);
  const [rail, setRail] = useState<Rail>("findings");
  const [pane, setPane] = useState<Pane>("diff");
  // One column read at full width; Escape or its button brings the desk back.
  const [expanded, setExpanded] = useState<Pane | null>(null);
  const [picked, setPicked] = useState("");
  const [focus, setFocus] = useState<{ line: number; nonce: number } | null>(null);
  const [local, setLocal] = useState<Fixes>(() => loadFixes(thread.id));
  // Findings picked to be fixed together, by key.
  const [selected, setSelected] = useState<ReadonlySet<string>>(() => new Set());
  const [spawning, setSpawning] = useState("");
  // Publishes made from here, by finding key: "" while in flight, then the
  // comment's URL, which covers the gap until the daemon's event lands.
  const [sent, setSent] = useState<Record<string, string>>({});
  const [custom, setCustom] = useState("");
  // Bumps whenever the desk should read the checkout again: the daemon saw it
  // move, the socket came back, or the desk was just opened.
  const [tick, setTick] = useState(0);
  const [checkedAt, setCheckedAt] = useState<number | null>(null);
  useEscapeClose(() => setExpanded(null), expanded !== null);

  // The review's requests, the first PR first. Checkouts beside it come from the
  // thread; the first PR's branch is the thread's own worktree.
  const requests = useMemo<ReviewRequest[]>(() => {
    const head = summary?.worktree ?? (loaded?.index === 0 ? loaded : undefined);
    return [
      { url: thread.reviewUrl ?? "", branch: head?.branch ?? "", base: head?.base ?? "" },
      ...(thread.checkouts ?? []).map((c) => ({ url: c.url, branch: c.worktree.branch, base: c.worktree.base })),
    ];
  }, [thread.reviewUrl, thread.checkouts, summary?.worktree, loaded]);
  const multi = requests.length > 1;
  const shown = Math.min(shownAt, requests.length - 1);
  const current = requests[shown];

  // Only the shown PR's diff is read. Each read takes a number, and only the
  // newest read's reply lands, so a late reply for another PR never shows.
  const reads = useRef(0);
  const readDiff = useCallback(
    (index: number) => {
      const mine = ++reads.current;
      rpc
        .call<Branch>("review.branch", { threadId: thread.id, index })
        .then((b) => {
          if (mine !== reads.current) return;
          setLoaded({ ...b, index });
          setReadError(null);
          setCheckedAt(Date.now());
        })
        .catch((e) => {
          if (mine === reads.current) setReadError({ index, message: e instanceof Error ? e.message : String(e) });
        });
    },
    [rpc, thread.id],
  );

  // The daemon watches the shown review's checkout and pushes review.changed
  // when a commit or an edit moves it. The beat keeps that watch alive; the
  // first beat also tells the desk to read, so the read follows the watch.
  useEffect(() => {
    let live = true;
    const beat = () => rpc.call("review.watch", { threadId: thread.id }).catch(() => undefined);
    void beat().finally(() => live && setTick((n) => n + 1));
    const timer = window.setInterval(() => void beat(), REVIEW_BEAT_MS);
    const offReconnect = rpc.onReconnect(() => setTick((n) => n + 1));
    const offChanged = rpc.onNotification(({ method, params }) => {
      if (method === "review.changed" && (params as { threadId?: string } | null)?.threadId === thread.id) {
        setTick((n) => n + 1);
      }
    });
    return () => {
      live = false;
      window.clearInterval(timer);
      offReconnect();
      offChanged();
    };
  }, [rpc, thread.id]);

  // The pipeline's build and fix subthreads edit this review's checkout. Read
  // the diff again whenever the last of them, or a review pass, goes idle, and
  // whenever the daemon reports a change.
  const build = thread.pipelineFrom ? threads.find((t) => t.id === thread.pipelineFrom) : undefined;
  const editing =
    working ||
    threads.some((t) => (t.id === thread.pipelineFrom || t.parentThreadId === thread.id) && (t.runningAgents ?? 0) > 0);
  useEffect(() => {
    if (!editing) readDiff(shown);
  }, [editing, readDiff, shown, tick]);

  // The shown PR's read, and its error. A read for another PR is not shown.
  const branch = loaded && loaded.index === shown ? loaded : null;
  const loadError = readError && readError.index === shown ? readError.message : "";

  const messages = thread.messages ?? [];
  const findings = useMemo(
    () => parseFindings(messages.filter((m) => m.author === "solo").map((m) => m.text)),
    [thread.messages],
  );
  /** The request a finding belongs to; findings with no PR number are the first PR's. */
  const prIndexOf = (f: Finding) => requestIndexOf(requests, f.pr);
  const files = branch?.diff.files ?? [];
  const file: DiffFileLike | undefined = files.find((f) => f.path === picked) ?? files[0];
  const totals = useMemo(
    () => files.reduce((t, f) => ({ add: t.add + f.additions, del: t.del + f.deletions }), { add: 0, del: 0 }),
    [files],
  );

  // Every fix this review handed off, oldest first. The daemon's record is the
  // source of truth; links an older build kept on this device come first so a
  // later daemon record for the same finding wins.
  const fixList = useMemo<ReviewFixLink[]>(() => {
    const recorded = thread.reviewFixes ?? [];
    const known = new Set(recorded.flatMap((x) => x.findings.map((f) => f.key)));
    const legacy = Object.entries(local).flatMap(([key, v]) =>
      v === "dismissed" || known.has(key) ? [] : [{ ...v, findings: [{ key, title: "" }] }],
    );
    return [...legacy, ...recorded];
  }, [local, thread.reviewFixes]);
  const linkOf = useMemo(() => {
    const m = new Map<string, ReviewFixLink>();
    for (const fix of fixList) for (const f of fix.findings) m.set(f.key, fix);
    return m;
  }, [fixList]);
  const isDismissed = (key: string) => local[key] === "dismissed" && !linkOf.has(key);
  const isOpen = (f: Finding) => !linkOf.has(f.key) && !isDismissed(f.key);

  const saveLocal = (next: Fixes) => {
    setLocal(next);
    setPref(fixesKey(thread.id), JSON.stringify(next));
  };

  const childOf = (link: FixLink) => threads.find((t) => t.id === link.threadId);
  const subthreads = threads.filter((t) => t.parentThreadId === thread.id);
  const canSubthread = !!summary?.worktree && subthreads.length < MAX_SUBTHREADS;
  const subthreadWhy = !summary?.worktree
    ? "This review reads the project's own checkout, so a fix needs its own worktree: use a new thread."
    : subthreads.length >= MAX_SUBTHREADS
      ? `A review starts at most ${MAX_SUBTHREADS} subthreads.`
      : "Works in this review's checkout and reports back here.";
  const kindWhy = (kind: ReviewFixKind) =>
    kind === "build"
      ? `Send it back to "${build?.title}", the build that made this branch`
      : kind === "subthread"
        ? subthreadWhy
        : "A thread of its own, in a new worktree cut from this branch";
  const kinds: ReviewFixKind[] = [...(build ? (["build"] as const) : []), "subthread", "thread"];

  /** Hands work to a thread. The daemon records which findings went where, so
   * the review lists the fix and the fix links back to the review. */
  const spawn = async (id: string, task: string, title: string, kind: ReviewFixKind, refs: ReviewFindingRef[]) => {
    setSpawning(`${id}:${kind}`);
    try {
      await rpc.call<{ threadId: string }>("review.fix", { threadId: thread.id, task, title, kind, findings: refs });
      onThreadsChanged();
      return true;
    } catch (e) {
      onError(e instanceof Error ? e.message : String(e));
      return false;
    } finally {
      setSpawning("");
    }
  };

  const publish = async (finding: Finding) => {
    setSent((s) => ({ ...s, [finding.key]: "" }));
    try {
      const { url } = await rpc.call<{ url: string }>("review.publish", { threadId: thread.id, finding });
      setSent((s) => ({ ...s, [finding.key]: url }));
    } catch (e) {
      setSent(({ [finding.key]: _, ...rest }) => rest);
      onError(e instanceof Error ? e.message : String(e));
    }
  };
  /** The word each finding's publish button names its own request by. */
  const forgeOf = (f: Finding) => (requestLabel(requests[prIndexOf(f)].url).startsWith("MR") ? "MR" : "PR");

  const review: ReviewOf = { requests, title: thread.title };
  /** A finding's ref names the PR it is about, so the daemon can tell same-titled findings apart. */
  const refOf = (f: Finding): ReviewFindingRef => {
    const pr = requestNumber(requests[prIndexOf(f)].url);
    return pr ? { key: f.key, title: f.title, pr } : { key: f.key, title: f.title };
  };
  const fixGroup = async (id: string, group: Finding[], kind: ReviewFixKind) => {
    if (await spawn(id, fixTask(group, review), fixTitle(group), kind, group.map(refOf))) setSelected(new Set());
  };

  /** Asks the reviewer to confirm a finished fix. A fix in this checkout is in
   * the diff already; one on its own branch is compared from here. */
  const recheck = (titles: string[], link: FixLink, child: ThreadSummary) => {
    const where =
      link.kind === "thread" && child.worktree?.branch
        ? ` on its own branch ${child.worktree.branch} (compare with: git diff HEAD...${child.worktree.branch})`
        : " in this checkout";
    const what = titles.length === 1 ? `"${titles[0]}"` : titles.map((t) => `"${t}"`).join(", ");
    onSend(
      `Re-check ${what}. The ${link.kind} "${child.title}" says it fixed ${titles.length === 1 ? "it" : "them"}${where}. Is it fixed, and did the fix break anything?`,
    );
  };

  /** Opens a finding: its PR, then its file and line. The file falls back to the
   * PR's first one if that PR does not change it. */
  const show = (f: Finding) => {
    setShown(prIndexOf(f));
    if (f.file) setPicked(f.file);
    if (f.line) setFocus({ line: f.line, nonce: (focus?.nonce ?? 0) + 1 });
    setPane("diff");
    if (expanded && expanded !== "diff") setExpanded(null);
  };

  const linkedIds = new Set(fixList.map((l) => l.threadId));
  const strays = subthreads.filter((t) => !linkedIds.has(t.id));
  const openList = findings.filter(isOpen);
  const openPerPr = requests.map((_, i) => openList.filter((f) => prIndexOf(f) === i).length);
  const picks = openList.filter((f) => selected.has(f.key));
  const toggle = (key: string) => {
    const next = new Set(selected);
    if (next.has(key)) next.delete(key);
    else next.add(key);
    setSelected(next);
  };

  const expandButton = (p: Pane) => (
    <button
      type="button"
      className="rv-expand ghost sm"
      aria-pressed={expanded === p}
      title={expanded === p ? "Back to three columns (Esc)" : `Read the ${PANE_LABEL[p]} at full width`}
      onClick={() => setExpanded(expanded === p ? null : p)}
    >
      {expanded === p ? "Collapse" : "Expand"}
    </button>
  );

  // One word for the header: what the review is doing, or that it is current.
  const fixing = subthreads.filter((t) => (t.runningAgents ?? 0) > 0).length + (build && (build.runningAgents ?? 0) > 0 ? 1 : 0);
  const status = working
    ? { label: "Reviewing", tone: "busy" }
    : fixing > 0
      ? { label: `Fixing in ${fixing}`, tone: "busy" }
      : loadError
        ? { label: "Checkout unreadable", tone: "err" }
        : { label: "Up to date", tone: "" };
  const readAt = checkedAt ? `Read at ${new Date(checkedAt).toLocaleTimeString()}` : "Reading the checkout";

  return (
    <div className="rv" data-pane={pane} data-expanded={expanded ?? undefined}>
      <header className="rv-head">
        {lead}
        <span className="rv-kind">{requestLabel(current.url)}</span>
        <div className="rv-title">
          <h1>{thread.title}</h1>
          <p>
            <code>{branch?.branch || current.branch || "…"}</code> <span aria-hidden="true">→</span>{" "}
            <code>{branch?.base || current.base || "…"}</code>
            {files.length > 0 && (
              <span className="rv-stats">
                {files.length} {files.length === 1 ? "file" : "files"} · <b className="add">+{totals.add}</b>{" "}
                <b className="del">−{totals.del}</b>
              </span>
            )}
            <span className={`rv-live-status ${status.tone}`} title={readAt} role="status">
              <i aria-hidden="true" />
              {status.label}
            </span>
          </p>
        </div>
        <div className="rv-actions">
          {current.url && (
            <button type="button" onClick={() => openExternal(current.url)} title={current.url}>
              Open on the forge ↗
            </button>
          )}
          <button type="button" onClick={() => readDiff(shown)} title="Read the diff again">
            Refresh
          </button>
        </div>
      </header>

      {pipeline}

      {multi && (
        <nav className="rv-prs" aria-label="Pull requests in this review">
          {requests.map((r, i) => (
            <button
              key={`${i}:${r.url}`}
              type="button"
              className={i === shown ? "on" : undefined}
              aria-current={i === shown ? "page" : undefined}
              title={r.url || r.branch}
              onClick={() => {
                if (i === shown) return;
                setShown(i);
                setFocus(null);
              }}
            >
              <span className="rv-kind">{requestLabel(r.url)}</span>
              <span className="rv-prs-branch">{r.branch}</span>
              <span className="rv-state">{openPerPr[i]} open</span>
            </button>
          ))}
        </nav>
      )}

      <nav className="rv-switch" aria-label="Review panes">
        {(["rail", "diff", "chat"] as const).map((p) => (
          <button key={p} type="button" className={pane === p ? "on" : ""} onClick={() => setPane(p)}>
            {p === "rail" ? `Findings ${openList.length || ""}` : p === "diff" ? "Diff" : "Reviewer"}
          </button>
        ))}
      </nav>

      <div className="rv-body">
        <aside className="rv-rail">
          <div className="rv-tabs rv-bar" role="tablist" aria-label="Review index">
            {(
              [
                ["findings", "Findings", openList.length],
                ["fixes", "Fixes", fixList.length + strays.length],
                ["files", "Files", files.length],
              ] as const
            ).map(([id, label, n]) => (
              <button key={id} type="button" role="tab" aria-selected={rail === id} className={rail === id ? "on" : ""} onClick={() => setRail(id)}>
                {label}
                {n > 0 && <span className="rv-count">{n}</span>}
              </button>
            ))}
            {expandButton("rail")}
          </div>

          {rail === "findings" && openList.length > 1 && (
            <div className={`rv-group${picks.length > 0 ? " on" : ""}`}>
              {picks.length === 0 ? (
                <>
                  <span>Tick findings to fix them together in one thread.</span>
                  <button type="button" className="ghost sm" onClick={() => setSelected(new Set(openList.map((f) => f.key)))}>
                    Select all
                  </button>
                </>
              ) : (
                <>
                  <strong>{picks.length} selected</strong>
                  {kinds.map((kind) => (
                    <button
                      key={kind}
                      type="button"
                      className="sm"
                      disabled={!!spawning || (kind === "subthread" && !canSubthread)}
                      title={kindWhy(kind)}
                      onClick={() => void fixGroup("group", picks, kind)}
                    >
                      {spawning === `group:${kind}` ? "Starting…" : FIX_LABEL[kind]}
                    </button>
                  ))}
                  <button type="button" className="ghost sm" onClick={() => setSelected(new Set())}>
                    Clear
                  </button>
                </>
              )}
            </div>
          )}

          <div className="rv-rail-body">
            {rail === "findings" &&
              (findings.length === 0 ? (
                <p className="rv-hint">
                  {working
                    ? "The reviewer is reading the change. Its findings land here."
                    : messages.length === 0
                      ? "Findings appear once the reviewer has read the change."
                      : "No findings. Ask the reviewer to look harder at an area, or read the diff yourself."}
                </p>
              ) : (
                findings.map((f) => {
                  const link = linkOf.get(f.key);
                  const dismissed = isDismissed(f.key);
                  const child = link ? childOf(link) : undefined;
                  const busy = (child?.runningAgents ?? 0) > 0;
                  const others = link ? link.findings.length - 1 : 0;
                  const comment = thread.reviewPublished?.find((x) => x.key === f.key)?.url || sent[f.key];
                  return (
                    <article key={f.key} className={`rv-finding sev-${f.severity}${dismissed ? " set-aside" : ""}${selected.has(f.key) && !link && !dismissed ? " picked" : ""}`}>
                      <div className="rv-finding-top">
                        {!link && !dismissed && (
                          <input
                            type="checkbox"
                            className="rv-pick"
                            checked={selected.has(f.key)}
                            onChange={() => toggle(f.key)}
                            aria-label={`Select "${f.title}" to fix together`}
                          />
                        )}
                        <button type="button" className="rv-finding-head" onClick={() => show(f)}>
                          <span className="rv-sev">{f.severity}</span>
                          {multi && <span className="rv-kind">{requestLabel(requests[prIndexOf(f)].url)}</span>}
                          <strong>{f.title}</strong>
                          {f.file && (
                            <code>
                              {f.file}
                              {f.line ? `:${f.line}` : ""}
                            </code>
                          )}
                        </button>
                      </div>
                      {f.detail && <p>{f.detail}</p>}
                      <div className="rv-finding-foot">
                        {dismissed ? (
                          <>
                            <span className="rv-state">Set aside</span>
                            <button type="button" className="sm" onClick={() => saveLocal(Object.fromEntries(Object.entries(local).filter(([k]) => k !== f.key)))}>
                              Reopen
                            </button>
                          </>
                        ) : link ? (
                          <>
                            <span className={`rv-state ${!child ? "" : busy ? "busy" : "done"}`}>
                              {!child ? "Fix thread removed" : busy ? "Fixing" : "Fix ready"} · {link.kind}
                              {others > 0 && ` · with ${others} more`}
                            </span>
                            {child && (
                              <button
                                type="button"
                                className="rv-trace sm"
                                title="Open the thread fixing this"
                                onClick={() => onOpenThread(link.threadId)}
                              >
                                → {child.title}
                              </button>
                            )}
                            {child && !busy && (
                              <button
                                type="button"
                                className="sm"
                                disabled={working}
                                onClick={() => recheck(titlesOf(link, findings), link, child)}
                              >
                                Re-check
                              </button>
                            )}
                          </>
                        ) : (
                          <>
                            {kinds.map((kind) => (
                              <button
                                key={kind}
                                type="button"
                                className="sm"
                                disabled={!!spawning || (kind === "subthread" && !canSubthread)}
                                title={kindWhy(kind)}
                                onClick={() => void fixGroup(f.key, [f], kind)}
                              >
                                {spawning === `${f.key}:${kind}` ? "Starting…" : FIX_LABEL[kind]}
                              </button>
                            ))}
                            <button type="button" className="ghost sm" onClick={() => saveLocal({ ...local, [f.key]: "dismissed" })}>
                              Set aside
                            </button>
                          </>
                        )}
                        {requests[prIndexOf(f)].url &&
                          (comment ? (
                            <button type="button" className="sm" title={comment} onClick={() => openExternal(comment)}>
                              Published ↗
                            </button>
                          ) : (
                            <button type="button" className="sm" disabled={comment === ""} onClick={() => void publish(f)}>
                              {comment === "" ? "Publishing…" : `Publish to ${forgeOf(f)}`}
                            </button>
                          ))}
                      </div>
                    </article>
                  );
                })
              ))}

            {rail === "fixes" && (
              <>
                <form className="rv-custom" onSubmit={(e) => e.preventDefault()}>
                  <textarea
                    value={custom}
                    onChange={(e) => setCustom(e.target.value)}
                    placeholder="Something you spotted? Describe the fix to hand off…"
                    rows={3}
                  />
                  <div>
                    {kinds.map((kind) => (
                      <button
                        key={kind}
                        type="button"
                        disabled={!custom.trim() || !!spawning || (kind === "subthread" && !canSubthread)}
                        title={kindWhy(kind)}
                        onClick={async () => {
                          const text = custom.trim();
                          const task = `${text}\n\n(From the review "${thread.title}" of ${reviewSubject(requests)}.)`;
                          if (await spawn("custom", task, text.split("\n")[0].slice(0, 80), kind, [])) setCustom("");
                        }}
                      >
                        {kind === "build" ? "Build" : kind === "subthread" ? "Subthread" : "New thread"}
                      </button>
                    ))}
                  </div>
                </form>
                {fixList.length + strays.length === 0 && <p className="rv-hint">Fixes you start from here are listed with their progress.</p>}
                {fixList.map((link, i) => (
                  <FixRow
                    key={`${link.threadId}:${i}`}
                    link={link}
                    findings={link.findings.map((ref) => ({ ref, finding: findings.find((f) => f.key === ref.key) }))}
                    child={childOf(link)}
                    onShow={show}
                    onOpen={onOpenThread}
                    onRecheck={working ? undefined : recheck}
                  />
                ))}
                {strays.map((t) => (
                  <FixRow
                    key={t.id}
                    link={{ threadId: t.id, kind: "subthread", findings: [] }}
                    findings={[]}
                    child={t}
                    onShow={show}
                    onOpen={onOpenThread}
                    onRecheck={working ? undefined : recheck}
                  />
                ))}
              </>
            )}

            {rail === "files" &&
              (files.length === 0 ? (
                <p className="rv-hint">{loadError ? "No diff to list." : "Reading the diff…"}</p>
              ) : (
                files.map((f) => {
                  const slash = f.path.lastIndexOf("/");
                  const here = findings.filter((x) => x.file === f.path && prIndexOf(x) === shown).length;
                  return (
                    <button
                      key={f.path}
                      type="button"
                      className={`rv-file${f.path === file?.path ? " on" : ""}`}
                      onClick={() => {
                        setPicked(f.path);
                        setPane("diff");
                      }}
                    >
                      <span className={`rv-status ${fileStatus(f)}`}>{fileStatus(f)[0].toUpperCase()}</span>
                      <span className="rv-path">
                        <i>{slash >= 0 ? f.path.slice(0, slash + 1) : ""}</i>
                        {f.path.slice(slash + 1)}
                      </span>
                      {here > 0 && <span className="rv-flag" title={`${here} findings`}>{here}</span>}
                      <span className="rv-delta">
                        <b className="add">+{f.additions}</b> <b className="del">−{f.deletions}</b>
                      </span>
                    </button>
                  );
                })
              ))}
          </div>
        </aside>

        <main className="rv-diff">
          {loadError ? (
            <div className="rv-empty">
              <p>Could not read the diff: {loadError}</p>
              <button type="button" onClick={() => readDiff(shown)}>
                Try again
              </button>
            </div>
          ) : !branch ? (
            <div className="rv-empty">Reading the diff…</div>
          ) : !file ? (
            <div className="rv-empty">This branch has no changes against {branch.base}.</div>
          ) : (
            <>
              <div className="rv-file-head rv-bar">
                <code>{file.path}</code>
                <span className="rv-delta">
                  <b className="add">+{file.additions}</b> <b className="del">−{file.deletions}</b>
                </span>
                {expandButton("diff")}
              </div>
              {branch.clipped && (
                <p className="rv-clip">This diff is very large, so only its first part is shown here. The reviewer reads the rest from the checkout.</p>
              )}
              <div className="rv-scroll">
                <ReviewDiff
                  key={`${shown}:${file.path}`}
                  file={file}
                  notes={findings.filter((f) => f.file === file.path && prIndexOf(f) === shown && !isDismissed(f.key))}
                  focus={focus}
                  onNote={() => {
                    setRail("findings");
                    if (expanded === "diff") setExpanded(null);
                  }}
                />
              </div>
            </>
          )}
        </main>

        <Margin
          thread={thread}
          findingCount={findings.length}
          working={working}
          reply={reply}
          onSend={onSend}
          onStop={onStop}
          expand={expandButton("chat")}
        />
      </div>
    </div>
  );
}

/** The titles a fix covers, read from the findings when they are still listed. */
function titlesOf(link: ReviewFixLink, findings: Finding[]): string[] {
  return link.findings.map((ref) => ref.title || findings.find((f) => f.key === ref.key)?.title || "a finding");
}

function FixRow({
  link,
  findings,
  child,
  onShow,
  onOpen,
  onRecheck,
}: {
  link: ReviewFixLink;
  /** The findings this fix covers; `finding` is absent once a later pass drops it. */
  findings: { ref: ReviewFindingRef; finding: Finding | undefined }[];
  child: ThreadSummary | undefined;
  onShow: (f: Finding) => void;
  onOpen: (id: string) => void;
  /** Absent while the reviewer is busy. */
  onRecheck?: (titles: string[], link: FixLink, child: ThreadSummary) => void;
}) {
  const busy = (child?.runningAgents ?? 0) > 0;
  const titles = findings.map(({ ref, finding }) => ref.title || finding?.title || "a finding");
  return (
    <div className="rv-fix">
      <div className="rv-fix-top">
        <div>
          <strong title={child?.title}>{child?.title ?? titles[0] ?? "Fix"}</strong>
          <span className={`rv-state ${!child ? "" : busy ? "busy" : "done"}`}>
            {!child ? "Thread removed" : busy ? "Working" : "Idle"} · {link.kind}
          </span>
        </div>
        {child && !busy && titles.length > 0 && (
          <button type="button" disabled={!onRecheck} onClick={() => onRecheck?.(titles, link, child)}>
            Re-check
          </button>
        )}
        {child && (
          <button type="button" onClick={() => onOpen(link.threadId)}>
            Open
          </button>
        )}
      </div>
      {findings.length > 0 && (
        <ul className="rv-fix-findings" aria-label="Findings this fix covers">
          {findings.map(({ ref, finding }, i) => (
            <li key={`${ref.key}:${i}`}>
              {finding ? (
                <button type="button" className={`sev-${finding.severity}`} onClick={() => onShow(finding)}>
                  <span className="rv-sev">{finding.severity}</span> {titles[i]}
                </button>
              ) : (
                <span>{titles[i]}</span>
              )}
            </li>
          ))}
        </ul>
      )}
    </div>
  );
}

/** What the reviewer is writing right now, minus the findings it files as cards. */
function LivePreview({ reply }: { reply: ReplySource }) {
  const line = useStreamingLine(reply);
  const text = line ? stripFindings(line.text) : "";
  return text ? (
    <div className="rv-live">
      <Markdown text={text} />
    </div>
  ) : null;
}

const ASKS = ["What is the riskiest part of this change?", "Look again for missing tests.", "Which of these findings would you block the merge on?"];

/** The conversation with the reviewer, set beside the diff. */
function Margin({
  thread,
  findingCount,
  working,
  reply,
  onSend,
  onStop,
  expand,
}: {
  thread: ThreadState;
  findingCount: number;
  working: boolean;
  reply: ReplySource | null;
  onSend: (text: string) => void;
  onStop: () => void;
  /** The control that widens this column to the whole desk. */
  expand: ReactNode;
}) {
  const [draft, setDraft] = useState("");
  const scroll = useRef<HTMLDivElement>(null);
  const messages = (thread.messages ?? []).filter((m) => m.author === "user" || m.author === "solo" || m.author === "subthread");

  useEffect(() => {
    const el = scroll.current;
    if (el) el.scrollTop = el.scrollHeight;
  }, [messages.length, working]);

  const send = () => {
    const text = draft.trim();
    if (!text) return;
    setDraft("");
    onSend(text);
  };
  const onKey = (e: KeyboardEvent<HTMLTextAreaElement>) => {
    if (e.key === "Enter" && !e.shiftKey && !e.nativeEvent.isComposing) {
      e.preventDefault();
      send();
    }
  };

  return (
    <section className="rv-margin" aria-label="Conversation with the reviewer">
      <div className="rv-margin-head rv-bar">
        <h2>Reviewer</h2>
        {expand}
      </div>
      <div className="rv-notes" ref={scroll}>
        {messages.length === 0 && !working && <p className="rv-hint">Ask about the change once the first read is done.</p>}
        {messages.map((m) => {
          if (m.author === "user") {
            return (
              <p key={m.id} className="rv-you">
                {m.text}
              </p>
            );
          }
          const body = m.author === "solo" ? stripFindings(m.text) : m.text;
          const filed = m.author === "solo" ? parseFindings([m.text]).length : 0;
          return (
            <article key={m.id} className={`rv-reply${m.author === "subthread" ? " report" : ""}`}>
              {m.author === "subthread" && <h3>A fix thread reported back</h3>}
              {body && <Markdown text={body} />}
              {filed > 0 && (
                <p className="rv-filed">
                  Filed {filed} {filed === 1 ? "finding" : "findings"} in the margin ({findingCount} in all).
                </p>
              )}
            </article>
          );
        })}
        {working && (
          <div className="rv-working">
            <span>Working…</span>
            <button type="button" onClick={onStop}>
              Stop
            </button>
          </div>
        )}
        {working && reply && <LivePreview reply={reply} />}
      </div>
      {messages.length > 0 && !working && (
        <div className="rv-asks">
          {ASKS.map((a) => (
            <button key={a} type="button" onClick={() => onSend(a)}>
              {a}
            </button>
          ))}
        </div>
      )}
      <div className="rv-ask">
        <textarea
          value={draft}
          rows={2}
          onChange={(e) => setDraft(e.target.value)}
          onKeyDown={onKey}
          placeholder={working ? "Steer the reviewer…" : "Ask the reviewer, or request another pass…"}
        />
        <button type="button" className="primary" disabled={!draft.trim()} onClick={send}>
          Send
        </button>
      </div>
    </section>
  );
}
