import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { copyText } from "../lib/clipboard";
import type { Rpc } from "../lib/rpc";
import {
  ago,
  checkoutCommand,
  checksSummary,
  commentCounts,
  countLabel,
  groupThreads,
  type Check,
  type PullComment,
  type PullDetail,
  type PullEvent,
  type PullRow,
  type PullThread,
  type RequestState,
} from "../lib/pullRequests";
import type { DiffFileLike } from "./DiffView";
import { Markdown } from "./Markdown";
import { ReviewDiff } from "./ReviewDiff";

const CHECK_MARK: Record<Check["state"], string> = { passing: "✓", failing: "✕", pending: "●", none: "–" };

export function Checks({ state }: { state: Check["state"] }) {
  return (
    <span className={`prs-check ${state}`} role="img" aria-label={`Checks ${state}`} title={`Checks ${state}`}>
      {CHECK_MARK[state]}
    </span>
  );
}

export function StateIcon({ state, draft }: { state: RequestState; draft?: boolean }) {
  const kind = draft && state === "open" ? "draft" : state;
  return (
    <svg className={`prs-state ${kind}`} viewBox="0 0 24 24" width="15" height="15" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round" role="img" aria-label={kind}>
      <circle cx="6" cy="6" r="2.5" />
      <circle cx="6" cy="18" r="2.5" />
      <circle cx="18" cy="18" r="2.5" />
      <path d="M6 8.5v7" />
      {state === "merged" ? (
        <path d="M6 8.5c0 5 4 9.5 9.5 9.5" />
      ) : (
        <path d="M18 15.5V9a3 3 0 0 0-3-3h-3m2.5-2.5L12 6l2.5 2.5" strokeDasharray={kind === "draft" ? "2 3" : undefined} />
      )}
    </svg>
  );
}

type Tab = "summary" | "timeline" | "code";
type Patch = { files: DiffFileLike[] | null; clipped: boolean };

const message = (e: unknown) => (e instanceof Error ? e.message : String(e));

/** One request beside the list: what it says, what happened to it and what it
 * changes, with the two things to do about it: review it or merge it. */
export function PullRequestDetail({
  rpc,
  row,
  onReview,
  onChanged,
  onClose,
}: {
  rpc: Rpc;
  row: PullRow;
  onReview: (projectId: string, url: string) => Promise<void>;
  /** The request changed on the forge, so the list is out of date. */
  onChanged: () => void;
  /** Back to the list, on a narrow window. */
  onClose: () => void;
}) {
  const [detail, setDetail] = useState<PullDetail | null>(null);
  const [error, setError] = useState("");
  const [tab, setTab] = useState<Tab>("summary");
  const [patch, setPatch] = useState<Patch | null>(null);
  const [patchError, setPatchError] = useState("");
  const [busy, setBusy] = useState<"" | "review" | "merge">("");
  const [actionError, setActionError] = useState("");
  const [copied, setCopied] = useState(false);
  const live = useRef(true);
  useEffect(() => {
    live.current = true;
    return () => {
      live.current = false;
    };
  }, []);

  const target = useMemo(() => ({ projectId: row.projectId, number: row.number }), [row.projectId, row.number]);

  const read = useCallback(async () => {
    setError("");
    try {
      const next = await rpc.call<PullDetail>("pr.view", target);
      if (live.current) setDetail(next);
    } catch (e) {
      if (live.current) setError(message(e));
    }
  }, [rpc, target]);

  // Read again when the listing shows the request has moved on.
  useEffect(() => {
    void read();
  }, [read, row.updatedAt]);

  // The diff can be large, so it is read only once the Code tab is opened.
  const headSha = detail?.headSha;
  useEffect(() => {
    if (tab !== "code" || !headSha) return;
    let current = true;
    setPatch(null);
    setPatchError("");
    rpc
      .call<Patch>("pr.diff", target)
      .then((p) => current && setPatch(p))
      .catch((e) => current && setPatchError(message(e)));
    return () => {
      current = false;
    };
  }, [rpc, target, tab, headSha]);

  const review = async () => {
    setBusy("review");
    setActionError("");
    try {
      await onReview(row.projectId, row.url);
    } catch (e) {
      if (live.current) setActionError(message(e));
    }
    if (live.current) setBusy("");
  };

  const merge = async (method: string) => {
    if (!detail) return;
    setBusy("merge");
    setActionError("");
    try {
      await rpc.call("pr.mergeRequest", { ...target, method, headSha: detail.headSha });
      onChanged();
      await read();
    } catch (e) {
      if (live.current) setActionError(message(e));
    }
    if (live.current) setBusy("");
  };

  const command = checkoutCommand(row.provider, row.number);
  const copy = async () => {
    setCopied(await copyText(command));
    window.setTimeout(() => live.current && setCopied(false), 1400);
  };

  const shown = detail ?? row;
  const checks = detail ? checksSummary(detail.checkRuns ?? []) : null;
  const counts = detail ? commentCounts(detail) : null;
  const comments = counts ? counts.general + counts.inline : 0;
  const partial = !!(detail?.threadsClipped || detail?.threadsError);
  const commentsLabel = countLabel(comments, partial);

  return (
    <article className="prs-pr">
      <header className="prs-head">
        <button type="button" className="prs-back" onClick={onClose}>
          ← List
        </button>
        <a className="prs-ref" href={row.url}>
          {row.repo.replace(/^(github|gitlab)\.com\//, "")} <strong>#{row.number}</strong> ↗
        </a>
        <span className="prs-actions">
          {detail && detail.state === "open" && (
            <MergeButton detail={detail} busy={busy === "merge"} disabled={busy !== ""} onMerge={merge} />
          )}
          <button
            type="button"
            onClick={() => void review()}
            disabled={busy !== ""}
            title="Check it out in a new worktree and open a review thread"
          >
            {busy === "review" ? "Checking out…" : "Review in a thread"}
          </button>
        </span>
      </header>
      {actionError && <p className="hint err-text">{actionError}</p>}

      <h3 className="prs-title">{shown.title}</h3>
      <p className="prs-byline">
        <StateIcon state={shown.state} draft={shown.draft} />
        <strong>{shown.author}</strong>
        <span>updated {ago(shown.updatedAt)}</span>
        {detail?.mergedAt && <span>merged {ago(detail.mergedAt)}{detail.mergedBy ? ` by ${detail.mergedBy}` : ""}</span>}
        <button type="button" className="prs-command" onClick={() => void copy()} title="Copy the checkout command">
          {copied ? "Copied" : command}
        </button>
      </p>
      <p className="prs-branches">
        <code>{shown.base}</code> ← <code>{shown.head}</code>
        <span className="prs-size">
          {detail?.changedFiles ? <span>{detail.changedFiles} files</span> : null}
          {(shown.additions || shown.deletions) ? (
            <>
              <span className="prs-add">+{(shown.additions ?? 0).toLocaleString()}</span>
              <span className="prs-del">−{(shown.deletions ?? 0).toLocaleString()}</span>
            </>
          ) : null}
        </span>
      </p>

      <div className="prs-tabs">
        <div className="view-toggle" role="tablist">
          {(["summary", "timeline", "code"] as const).map((t) => (
            <button key={t} role="tab" aria-selected={tab === t} className={tab === t ? "primary" : undefined} onClick={() => setTab(t)}>
              {t[0].toUpperCase() + t.slice(1)}
            </button>
          ))}
        </div>
        {checks && (
          <span className="prs-checks-verdict">
            <span className="prs-comment-count">
              {commentsLabel ? `${commentsLabel} ${comments === 1 && !partial ? "comment" : "comments"}` : "Comments incomplete"}
            </span>
            <Checks state={checks.state} /> {checks.text}
          </span>
        )}
      </div>

      {error && (
        <p className="hint err-text">
          {error}{" "}
          <button type="button" onClick={() => void read()}>
            Retry
          </button>
        </p>
      )}
      {!detail ? (
        !error && <p className="hint">Reading #{row.number}…</p>
      ) : tab === "summary" ? (
        <Summary detail={detail} provider={row.provider} onRetry={() => void read()} />
      ) : tab === "timeline" ? (
        <Timeline detail={detail} />
      ) : patchError ? (
        <p className="hint err-text">{patchError}</p>
      ) : !patch ? (
        <p className="hint">Reading the diff…</p>
      ) : (
        <Code patch={patch} />
      )}
    </article>
  );
}

/** Merging writes to the forge and cannot be undone, so it takes two presses
 * and names the branch it lands on. */
function MergeButton({
  detail,
  busy,
  disabled,
  onMerge,
}: {
  detail: PullDetail;
  busy: boolean;
  disabled: boolean;
  onMerge: (method: string) => void;
}) {
  const [asking, setAsking] = useState(false);
  const [method, setMethod] = useState("squash");
  const why = detail.draft ? "A draft cannot be merged" : detail.conflicting ? "It has merge conflicts" : "";
  if (busy) return <button disabled>Merging…</button>;
  if (!asking) {
    return (
      <button type="button" className="primary" onClick={() => setAsking(true)} disabled={disabled || !!why} title={why || undefined}>
        Merge
      </button>
    );
  }
  return (
    <span className="prs-merge-confirm">
      <select aria-label="Merge method" value={method} onChange={(e) => setMethod(e.target.value)}>
        <option value="squash">Squash</option>
        <option value="merge">Merge commit</option>
        <option value="rebase">Rebase</option>
      </select>
      <button
        type="button"
        className="primary"
        disabled={disabled}
        onClick={() => {
          setAsking(false);
          onMerge(method);
        }}
      >
        Merge into {detail.base}
      </button>
      <button type="button" onClick={() => setAsking(false)}>
        Cancel
      </button>
    </span>
  );
}

const VERDICT: Record<string, string> = {
  requested: "review requested",
  approved: "approved",
  changes_requested: "requested changes",
  commented: "commented",
  dismissed: "review dismissed",
};

function Summary({ detail, provider, onRetry }: { detail: PullDetail; provider: PullRow["provider"]; onRetry: () => void }) {
  const [newestFirst, setNewestFirst] = useState(true);
  const comments = (detail.events ?? []).filter((e) => e.kind !== "commit");
  const ordered = newestFirst ? [...comments].reverse() : comments;
  const checks = detail.checkRuns ?? [];
  // GitLab reads general and inline comments together, so both can fall short.
  const short = provider === "gitlab" && !!(detail.threadsClipped || detail.threadsError);
  const said = countLabel(comments.length, short);
  return (
    <>
      <dl className="prs-facts">
        <div>
          <dt>Reviewers</dt>
          <dd>
            {detail.reviewers?.length
              ? detail.reviewers.map((r) => (
                  <span key={r.name} className={`prs-reviewer ${r.state}`}>
                    {r.name} <small>{VERDICT[r.state]}</small>
                  </span>
                ))
              : "None"}
          </dd>
        </div>
        <div>
          <dt>Assignees</dt>
          <dd>{detail.assignees?.join(", ") || "None"}</dd>
        </div>
        <div>
          <dt>Labels</dt>
          <dd>
            {detail.labels?.length
              ? detail.labels.map((l) => (
                  <span key={l.name} className="prs-label" style={l.color ? { borderColor: `#${l.color}` } : undefined}>
                    {l.name}
                  </span>
                ))
              : "None"}
          </dd>
        </div>
      </dl>
      <details className="prs-section" open>
        <summary>Description</summary>
        {detail.body?.trim() ? <Markdown text={detail.body} untrusted /> : <p className="hint">No description.</p>}
      </details>
      <details className="prs-section" open={checks.some((c) => c.state === "failing")}>
        <summary>Checks ({checks.length})</summary>
        <ul className="prs-check-list">
          {checks.map((c, i) => (
            <li key={`${c.name}-${i}`}>
              <Checks state={c.state} />
              {c.url ? <a href={c.url}>{c.name}</a> : <span>{c.name}</span>}
            </li>
          ))}
        </ul>
      </details>
      <details className="prs-section" open>
        <summary>Comments{said && ` (${said})`}</summary>
        {comments.length > 1 && (
          <button type="button" className="ghost sm" onClick={() => setNewestFirst((v) => !v)}>
            {newestFirst ? "Newest first" : "Oldest first"}
          </button>
        )}
        {comments.length === 0 && (
          <p className="hint">{short ? "Comments may be missing; see Review comments below." : "No comments yet."}</p>
        )}
        {ordered.map((e, i) => (
          <Said key={`${e.at}-${i}`} event={e} />
        ))}
      </details>
      <ReviewComments detail={detail} provider={provider} onRetry={onRetry} />
    </>
  );
}

/** The inline discussions on the diff, file by file, saying so when some are
 * missing. */
function ReviewComments({ detail, provider, onRetry }: { detail: PullDetail; provider: PullRow["provider"]; onRetry: () => void }) {
  const { threads = [], threadsClipped, threadsError } = detail;
  const partial = !!(threadsClipped || threadsError);
  const count = countLabel(threads.reduce((n, t) => n + t.comments.length, 0), partial);
  return (
    <details className="prs-section" open>
      <summary>Review comments{count && ` (${count})`}</summary>
      {threadsError && (
        <p className="prs-problem" role="alert">
          {threadsError.charAt(0).toUpperCase() + threadsError.slice(1)}{" "}
          <button type="button" className="sm" onClick={onRetry}>
            Retry
          </button>
        </p>
      )}
      {threadsClipped && (
        <p className="prs-problem">
          Some review comments are not shown.{" "}
          <a href={detail.url}>Read them all on {provider === "gitlab" ? "GitLab" : "GitHub"} ↗</a>
        </p>
      )}
      {threads.length === 0 && !partial && <p className="hint">No comments on the diff.</p>}
      {groupThreads(threads).map((file) => (
        <section key={file.path} className="prs-file-threads" aria-label={file.path}>
          <h4>{file.path}</h4>
          {file.threads.map((t, i) => (
            <InlineThread key={t.url ?? i} thread={t} />
          ))}
        </section>
      ))}
    </details>
  );
}

/** One discussion. A resolved one starts folded, and its Markdown is built only
 * while it is open. */
function InlineThread({ thread }: { thread: PullThread }) {
  const [open, setOpen] = useState(!thread.resolved);
  return (
    <details className="prs-thread" open={open} onToggle={(e) => setOpen(e.currentTarget.open)}>
      <summary>
        <code>
          {thread.path}
          {thread.line ? `:${thread.line}` : ""}
        </code>
        {thread.resolved && <span className="prs-tag resolved">Resolved</span>}
        {thread.outdated && <span className="prs-tag">Outdated</span>}
        {thread.url && <a href={thread.url}>↗</a>}
      </summary>
      {open && thread.comments.map((c, i) => <Said key={c.url ?? `${c.at}-${i}`} event={c} />)}
    </details>
  );
}

/** A comment or a review with its text. */
function Said({ event }: { event: PullComment & Partial<Pick<PullEvent, "kind" | "state">> }) {
  return (
    <section className="prs-comment">
      <header>
        <strong>{event.author}</strong>
        {event.kind === "review" && <span className={`prs-reviewer ${event.state}`}>{VERDICT[event.state ?? ""] ?? event.state}</span>}
        <time dateTime={event.at}>{ago(event.at)}</time>
        {event.url && <a href={event.url}>↗</a>}
      </header>
      {event.body?.trim() && <Markdown text={event.body} untrusted />}
    </section>
  );
}

function Timeline({ detail }: { detail: PullDetail }) {
  const events = detail.events ?? [];
  return (
    <ol className="prs-timeline">
      <li>
        <strong>{detail.author}</strong> opened this <time>{ago(detail.createdAt)}</time>
      </li>
      {events.map((e, i) =>
        e.kind === "commit" ? (
          <li key={`${e.sha}-${i}`}>
            <code>{e.sha?.slice(0, 7)}</code> {e.body} <span className="hint">{e.author}</span> <time>{ago(e.at)}</time>
          </li>
        ) : (
          <li key={`${e.at}-${i}`}>
            <Said event={e} />
          </li>
        ),
      )}
      {detail.state !== "open" && (
        <li>
          {detail.state === "merged" ? <strong>{detail.mergedBy}</strong> : null}{" "}
          {detail.state === "merged" ? "merged this" : "Closed"}{" "}
          <time>{ago(detail.mergedAt ?? detail.closedAt ?? detail.updatedAt)}</time>
        </li>
      )}
    </ol>
  );
}

/** The changed files, one drawn at a time: a request can touch hundreds. */
function Code({ patch }: { patch: Patch }) {
  const files = patch.files ?? [];
  const [at, setAt] = useState(0);
  const file = files[at] ?? files[0];
  if (!file) return <p className="hint">No file changes.</p>;
  return (
    <div className="prs-code">
      {patch.clipped && <p className="hint">This diff is too large to show whole; the rest is on the forge.</p>}
      <ul className="prs-files">
        {files.map((f, i) => (
          <li key={f.path}>
            <button type="button" className={f === file ? "on" : undefined} onClick={() => setAt(i)} title={f.path}>
              <span>{f.path}</span>
              <span className="prs-add">+{f.additions}</span>
              <span className="prs-del">−{f.deletions}</span>
            </button>
          </li>
        ))}
      </ul>
      <div className="rv prs-diff">
        <ReviewDiff key={file.path} file={file} notes={NO_NOTES} focus={null} onNote={ignore} />
      </div>
    </div>
  );
}

const NO_NOTES: never[] = [];
const ignore = () => undefined;
