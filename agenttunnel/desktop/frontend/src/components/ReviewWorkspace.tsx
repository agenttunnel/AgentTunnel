import { useCallback, useEffect, useMemo, useRef, useState, type KeyboardEvent, type ReactNode } from "react";
import type { ThreadState, ThreadSummary } from "../App";
import { getPref, setPref } from "../lib/prefs";
import { useStreamingLine, type ReplySource } from "../lib/liveLog";
import { openExternal, type Rpc } from "../lib/rpc";
import { fixTask, parseFindings, stripFindings, type Finding } from "../lib/reviewFindings";
import { fileStatus, type DiffFileLike, type DiffLike } from "./DiffView";
import { Markdown } from "./Markdown";
import { ReviewDiff } from "./ReviewDiff";

/** The daemon refuses a fifth subthread; the button says so before it comes to that. */
const MAX_SUBTHREADS = 4;

type Branch = { branch: string; base: string; url: string; clipped: boolean; diff: DiffLike };
type FixLink = { threadId: string; kind: "subthread" | "thread" };
/** What became of each finding: handed to a thread, or set aside. */
type Fixes = Record<string, FixLink | "dismissed">;
type Rail = "findings" | "fixes" | "files";
type Pane = "rail" | "diff" | "chat";

const fixesKey = (threadId: string) => `at.reviewFixes.${threadId}`;

function loadFixes(threadId: string): Fixes {
  try {
    const v = JSON.parse(getPref(fixesKey(threadId)) ?? "{}");
    return v && typeof v === "object" ? (v as Fixes) : {};
  } catch {
    return {};
  }
}

/** "PR #7" or "MR !7" from the request link; the plain branch has no number. */
function requestLabel(url: string): string {
  const pr = /\/pull\/(\d+)/.exec(url);
  if (pr) return `PR #${pr[1]}`;
  const mr = /\/merge_requests\/(\d+)/.exec(url);
  return mr ? `MR !${mr[1]}` : "Branch";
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
}: ReviewWorkspaceProps) {
  const [branch, setBranch] = useState<Branch | null>(null);
  const [loadError, setLoadError] = useState("");
  const [rail, setRail] = useState<Rail>("findings");
  const [pane, setPane] = useState<Pane>("diff");
  const [picked, setPicked] = useState("");
  const [focus, setFocus] = useState<{ line: number; nonce: number } | null>(null);
  const [fixes, setFixes] = useState<Fixes>(() => loadFixes(thread.id));
  const [spawning, setSpawning] = useState("");
  const [custom, setCustom] = useState("");

  const load = useCallback(() => {
    let live = true;
    rpc
      .call<Branch>("review.branch", { threadId: thread.id })
      .then((b) => {
        if (!live) return;
        setBranch(b);
        setLoadError("");
      })
      .catch((e) => live && setLoadError(e instanceof Error ? e.message : String(e)));
    return () => {
      live = false;
    };
  }, [rpc, thread.id]);

  // The first pass fetches the base branch, so read the diff again each time a pass ends.
  useEffect(() => (working ? undefined : load()), [working, load]);

  const messages = thread.messages ?? [];
  const findings = useMemo(
    () => parseFindings(messages.filter((m) => m.author === "solo").map((m) => m.text)),
    [thread.messages],
  );
  const files = branch?.diff.files ?? [];
  const file: DiffFileLike | undefined = files.find((f) => f.path === picked) ?? files[0];
  const totals = useMemo(
    () => files.reduce((t, f) => ({ add: t.add + f.additions, del: t.del + f.deletions }), { add: 0, del: 0 }),
    [files],
  );

  const saveFixes = (next: Fixes) => {
    setFixes(next);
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

  const spawn = async (key: string, task: string, title: string, subthread: boolean) => {
    setSpawning(key + (subthread ? ":sub" : ":new"));
    try {
      const res = await rpc.call<{ threadId: string }>("review.fix", { threadId: thread.id, task, title, subthread });
      saveFixes({ ...fixes, [key]: { threadId: res.threadId, kind: subthread ? "subthread" : "thread" } });
      onThreadsChanged();
      return true;
    } catch (e) {
      onError(e instanceof Error ? e.message : String(e));
      return false;
    } finally {
      setSpawning("");
    }
  };

  const review = { url: branch?.url ?? thread.reviewUrl ?? "", branch: branch?.branch ?? "", base: branch?.base ?? "" };
  const fixFinding = (f: Finding, subthread: boolean) =>
    void spawn(f.key, fixTask(f, review), `Fix: ${f.title}`.slice(0, 80), subthread);

  const show = (f: Finding) => {
    if (f.file && files.some((x) => x.path === f.file)) setPicked(f.file);
    if (f.line) setFocus({ line: f.line, nonce: (focus?.nonce ?? 0) + 1 });
    setPane("diff");
  };

  const linked = Object.entries(fixes).filter((e): e is [string, FixLink] => e[1] !== "dismissed");
  const linkedIds = new Set(linked.map(([, l]) => l.threadId));
  const strays = subthreads.filter((t) => !linkedIds.has(t.id));
  const openFindings = findings.filter((f) => fixes[f.key] === undefined).length;

  return (
    <div className="rv" data-pane={pane}>
      <header className="rv-head">
        {lead}
        <span className="rv-kind">{requestLabel(review.url)}</span>
        <div className="rv-title">
          <h1>{thread.title}</h1>
          <p>
            <code>{review.branch || "…"}</code> <span aria-hidden="true">→</span> <code>{review.base || "…"}</code>
            {files.length > 0 && (
              <span className="rv-stats">
                {files.length} {files.length === 1 ? "file" : "files"} · <b className="add">+{totals.add}</b>{" "}
                <b className="del">−{totals.del}</b>
              </span>
            )}
          </p>
        </div>
        <div className="rv-actions">
          {review.url && (
            <button type="button" onClick={() => openExternal(review.url)} title={review.url}>
              Open on the forge ↗
            </button>
          )}
          <button type="button" onClick={() => void load()} title="Read the diff again">
            Refresh
          </button>
        </div>
      </header>

      <nav className="rv-switch" aria-label="Review panes">
        {(["rail", "diff", "chat"] as const).map((p) => (
          <button key={p} type="button" className={pane === p ? "on" : ""} onClick={() => setPane(p)}>
            {p === "rail" ? `Findings ${openFindings || ""}` : p === "diff" ? "Diff" : "Reviewer"}
          </button>
        ))}
      </nav>

      <div className="rv-body">
      <aside className="rv-rail">
        <div className="rv-tabs" role="tablist" aria-label="Review index">
          {(
            [
              ["findings", "Findings", openFindings],
              ["fixes", "Fixes", linked.length + strays.length],
              ["files", "Files", files.length],
            ] as const
          ).map(([id, label, n]) => (
            <button key={id} type="button" role="tab" aria-selected={rail === id} className={rail === id ? "on" : ""} onClick={() => setRail(id)}>
              {label}
              {n > 0 && <span className="rv-count">{n}</span>}
            </button>
          ))}
        </div>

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
                const state = fixes[f.key];
                const link = state && state !== "dismissed" ? state : null;
                const child = link ? childOf(link) : undefined;
                return (
                  <article key={f.key} className={`rv-finding sev-${f.severity}${state === "dismissed" ? " set-aside" : ""}`}>
                    <button type="button" className="rv-finding-head" onClick={() => show(f)}>
                      <span className="rv-sev">{f.severity}</span>
                      <strong>{f.title}</strong>
                      {f.file && (
                        <code>
                          {f.file}
                          {f.line ? `:${f.line}` : ""}
                        </code>
                      )}
                    </button>
                    {f.detail && <p>{f.detail}</p>}
                    <div className="rv-finding-foot">
                      {state === "dismissed" ? (
                        <>
                          <span className="rv-state">Set aside</span>
                          <button type="button" onClick={() => saveFixes(Object.fromEntries(Object.entries(fixes).filter(([k]) => k !== f.key)))}>
                            Reopen
                          </button>
                        </>
                      ) : link && child ? (
                        <>
                          <span className={`rv-state ${(child.runningAgents ?? 0) > 0 ? "busy" : "done"}`}>
                            {(child.runningAgents ?? 0) > 0 ? "Fixing" : "Fix ready"} · {link.kind}
                          </span>
                          <button type="button" onClick={() => onOpenThread(link.threadId)}>
                            Open
                          </button>
                        </>
                      ) : (
                        <>
                          <button
                            type="button"
                            disabled={!canSubthread || !!spawning}
                            title={subthreadWhy}
                            onClick={() => fixFinding(f, true)}
                          >
                            {spawning === f.key + ":sub" ? "Starting…" : "Fix in subthread"}
                          </button>
                          <button
                            type="button"
                            disabled={!!spawning}
                            title="A thread of its own, in a new worktree cut from this branch"
                            onClick={() => fixFinding(f, false)}
                          >
                            {spawning === f.key + ":new" ? "Starting…" : "Fix in new thread"}
                          </button>
                          <button type="button" className="quiet" onClick={() => saveFixes({ ...fixes, [f.key]: "dismissed" })}>
                            Set aside
                          </button>
                        </>
                      )}
                    </div>
                  </article>
                );
              })
            ))}

          {rail === "fixes" && (
            <>
              <form
                className="rv-custom"
                onSubmit={(e) => e.preventDefault()}
              >
                <textarea
                  value={custom}
                  onChange={(e) => setCustom(e.target.value)}
                  placeholder="Something you spotted? Describe the fix to hand off…"
                  rows={3}
                />
                <div>
                  {(
                    [
                      [true, "Subthread"],
                      [false, "New thread"],
                    ] as const
                  ).map(([sub, label]) => (
                    <button
                      key={label}
                      type="button"
                      disabled={!custom.trim() || !!spawning || (sub && !canSubthread)}
                      title={sub ? subthreadWhy : "A thread of its own, in a new worktree cut from this branch"}
                      onClick={async () => {
                        const key = `custom:${Date.now()}`;
                        const task = `${custom.trim()}\n\n(From a review of ${review.url || `branch ${review.branch}`}, branch ${review.branch}.)`;
                        if (await spawn(key, task, custom.trim().split("\n")[0].slice(0, 80), sub)) setCustom("");
                      }}
                    >
                      {label}
                    </button>
                  ))}
                </div>
              </form>
              {linked.length + strays.length === 0 && <p className="rv-hint">Fixes you start from here are listed with their progress.</p>}
              {linked.map(([key, link]) => (
                <FixRow
                  key={key}
                  title={findings.find((f) => f.key === key)?.title ?? childOf(link)?.title ?? "Fix"}
                  link={link}
                  child={childOf(link)}
                  onOpen={onOpenThread}
                />
              ))}
              {strays.map((t) => (
                <FixRow key={t.id} title={t.title} link={{ threadId: t.id, kind: "subthread" }} child={t} onOpen={onOpenThread} />
              ))}
            </>
          )}

          {rail === "files" &&
            (files.length === 0 ? (
              <p className="rv-hint">{loadError ? "No diff to list." : "Reading the diff…"}</p>
            ) : (
              files.map((f) => {
                const slash = f.path.lastIndexOf("/");
                const here = findings.filter((x) => x.file === f.path).length;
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
            <button type="button" onClick={() => void load()}>
              Try again
            </button>
          </div>
        ) : !branch ? (
          <div className="rv-empty">Reading the diff…</div>
        ) : !file ? (
          <div className="rv-empty">This branch has no changes against {branch.base}.</div>
        ) : (
          <>
            <div className="rv-file-head">
              <code>{file.path}</code>
              <span className="rv-delta">
                <b className="add">+{file.additions}</b> <b className="del">−{file.deletions}</b>
              </span>
            </div>
            {branch.clipped && (
              <p className="rv-clip">This diff is very large, so only its first part is shown here. The reviewer reads the rest from the checkout.</p>
            )}
            <div className="rv-scroll">
              <ReviewDiff
                key={file.path}
                file={file}
                notes={findings.filter((f) => f.file === file.path && fixes[f.key] !== "dismissed")}
                focus={focus}
                onNote={() => setRail("findings")}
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
      />
      </div>
    </div>
  );
}

function FixRow({
  title,
  link,
  child,
  onOpen,
}: {
  title: string;
  link: FixLink;
  child: ThreadSummary | undefined;
  onOpen: (id: string) => void;
}) {
  const busy = (child?.runningAgents ?? 0) > 0;
  return (
    <div className="rv-fix">
      <div>
        <strong>{title}</strong>
        <span className={`rv-state ${!child ? "" : busy ? "busy" : "done"}`}>
          {!child ? "Thread removed" : busy ? "Working" : "Idle"} · {link.kind}
        </span>
      </div>
      {child && (
        <button type="button" onClick={() => onOpen(link.threadId)}>
          Open
        </button>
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
}: {
  thread: ThreadState;
  findingCount: number;
  working: boolean;
  reply: ReplySource | null;
  onSend: (text: string) => void;
  onStop: () => void;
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
      <h2>Reviewer</h2>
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
        <button type="button" disabled={!draft.trim()} onClick={send}>
          Send
        </button>
      </div>
    </section>
  );
}
