import { useState } from "react";
import type { ThreadSummary } from "../lib/appTypes";

/**
 * The way back from a fix to the review that asked for it: a strip above a
 * thread that a review handed findings to, naming the review and the findings.
 * The daemon derives it from the review's own fix records, so it holds for a
 * subthread, a thread of its own, and a build the review sent work back to.
 */
export function ReviewOrigin({
  threads,
  threadId,
  onOpenThread,
}: {
  threads: ThreadSummary[];
  threadId: string;
  onOpenThread: (id: string) => void;
}) {
  const [open, setOpen] = useState(false);
  const origins = threads.find((t) => t.id === threadId)?.fixOf;
  if (!origins?.length) return null;
  return (
    <nav className="pipeline review-origin" aria-label="Review this thread fixes">
      {origins.map((o) => {
        const review = threads.find((t) => t.id === o.reviewId);
        const n = o.findings.length;
        return (
          <div key={o.reviewId} className="ro-row">
            <span className="ro-label">
              Fixing {n} {n === 1 ? "finding" : "findings"} from
            </span>
            {review ? (
              <button type="button" className="pl-stage" title="Open the review" onClick={() => onOpenThread(review.id)}>
                <span className="pl-name">Review</span>
                <span className="pl-title">{review.title}</span>
              </button>
            ) : (
              <span className="pl-stage empty">a deleted review</span>
            )}
            <button type="button" className="ghost sm" aria-expanded={open} onClick={() => setOpen(!open)}>
              {open ? "Hide findings" : "Show findings"}
            </button>
            {open && (
              <ul className="ro-findings">
                {o.findings.map((f, i) => (
                  <li key={`${f.key}:${i}`}>{f.title}</li>
                ))}
              </ul>
            )}
          </div>
        );
      })}
    </nav>
  );
}
