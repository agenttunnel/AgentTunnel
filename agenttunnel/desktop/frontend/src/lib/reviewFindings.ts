// The issues a review agent reports. The agent writes them as one JSON array in
// a ```findings fence (see the interview prompt); the review view lifts them out
// of the transcript so each can be handed to a thread. Nothing else about a
// review is parsed: the prose around the fence is shown as written.

import { requestLabel, requestNumber } from "./reviewBatch";

export type Severity = "high" | "medium" | "low" | "nit";

export type Finding = {
  /** Same issue, same key: a later pass that repeats a finding replaces it. */
  key: string;
  severity: Severity;
  /** The PR or MR number the finding is about; 0 when it names none (the first request). */
  pr: number;
  file: string;
  /** Line in the branch's version of the file; 0 when it is about the whole file. */
  line: number;
  title: string;
  detail: string;
};

export const SEVERITY_RANK: Record<Severity, number> = { high: 0, medium: 1, low: 2, nit: 3 };

const CLOSED_FENCE = /```findings[^\n]*\n([\s\S]*?)```/g;
// A reply still streaming may hold an opening fence with no end yet.
const OPEN_FENCE = /```findings[\s\S]*$/;

function severityOf(v: unknown): Severity {
  return v === "high" || v === "medium" || v === "low" || v === "nit" ? v : "low";
}

/** A PR number as the agent writes it: a positive integer, or its digits as a string. */
function prOf(v: unknown): number {
  if (typeof v === "number") return Number.isInteger(v) && v > 0 ? v : 0;
  if (typeof v === "string" && /^\d+$/.test(v.trim())) return Math.max(0, Number(v));
  return 0;
}

/** The findings in the given agent messages, oldest first, worst first. A
 * fence that is not valid JSON, or an entry with no title, is skipped. */
export function parseFindings(texts: readonly string[]): Finding[] {
  const byKey = new Map<string, Finding>();
  for (const text of texts) {
    for (const m of text.matchAll(CLOSED_FENCE)) {
      let list: unknown;
      try {
        list = JSON.parse(m[1]);
      } catch {
        continue;
      }
      if (!Array.isArray(list)) continue;
      for (const raw of list) {
        if (!raw || typeof raw !== "object") continue;
        const r = raw as Record<string, unknown>;
        const title = typeof r.title === "string" ? r.title.trim() : "";
        if (!title) continue;
        const file = typeof r.file === "string" ? r.file.trim() : "";
        const line = typeof r.line === "number" && Number.isFinite(r.line) && r.line > 0 ? Math.floor(r.line) : 0;
        const pr = prOf(r.pr);
        // The PR prefix only when there is one, so keys from single reviews stay as they were.
        const key = `${pr ? `#${pr} ` : ""}${file}:${line}:${title.toLowerCase()}`;
        byKey.set(key, {
          key,
          severity: severityOf(r.severity),
          pr,
          file,
          line,
          title,
          detail: typeof r.detail === "string" ? r.detail.trim() : "",
        });
      }
    }
  }
  return [...byKey.values()].sort((a, b) => SEVERITY_RANK[a.severity] - SEVERITY_RANK[b.severity]);
}

/** The message without its findings fences: they are shown as cards instead. */
export function stripFindings(text: string): string {
  return text.replace(CLOSED_FENCE, "").replace(OPEN_FENCE, "").replace(/\n{3,}/g, "\n\n").trim();
}

/** A review thread's chat shows the reviewer's prose, with a filed-findings
 * fence pointed at the Review view instead of rendered as raw JSON. */
export function reviewChatText(author: string, text: string): string {
  if (author !== "solo") return text;
  const filed = parseFindings([text]).length;
  const prose = stripFindings(text);
  if (filed === 0) return prose;
  const note = `Filed ${filed} ${filed === 1 ? "finding" : "findings"} — see Review.`;
  return prose ? `${prose}\n\n${note}` : note;
}

/** One request a review covers: a PR or MR link, or a plain branch with no link. */
export type ReviewRequest = { url: string; branch: string; base: string };
/** What a fix is briefed with: every request the review covers, the first PR first. */
export type ReviewOf = { requests: readonly ReviewRequest[]; title?: string };

/** The index of the request a finding is about: the one whose PR number it names,
 * else the first. A finding that names a PR the review does not cover also falls to the first. */
export function requestIndexOf(requests: readonly ReviewRequest[], pr: number): number {
  const i = pr > 0 ? requests.findIndex((r) => requestNumber(r.url) === pr) : -1;
  return i < 0 ? 0 : i;
}

/** What a review covers, in words: its links, or the branch for one with none. */
export function reviewSubject(requests: readonly ReviewRequest[]): string {
  return requests.map((r) => r.url || `branch ${r.branch}`).join(", ");
}

/** The brief a fix thread starts from, for one finding or a group handed to
 * the same thread. Self-contained: the thread has not read the review, so it
 * names the review it came from. With several requests each finding names its PR. */
export function fixTask(findings: readonly Finding[], review: ReviewOf): string {
  const { requests } = review;
  const multi = requests.length > 1;
  const first = requests[0];
  const one = findings.length === 1;
  const label = (r: ReviewRequest) => (r.url ? requestLabel(r.url) : `branch ${r.branch}`);
  const lines = [
    multi
      ? `${one ? "Resolve this issue" : `Resolve these ${findings.length} issues`} found while reviewing ${requests.length} requests together:`
      : `${one ? "Resolve this issue" : `Resolve these ${findings.length} issues`} found while reviewing ${reviewSubject(requests)} (branch ${first.branch}, compared with ${first.base}).`,
  ];
  if (multi) for (const r of requests) lines.push(`- ${label(r)}${r.url ? `: ${r.url}` : ""} (branch ${r.branch}, compared with ${r.base})`);
  if (review.title) lines.push(`They come from the review thread "${review.title}".`);
  findings.forEach((f, i) => {
    const location = f.file ? `${f.file}${f.line ? `:${f.line}` : ""}` : "the change as a whole";
    const where = multi ? `${label(requests[requestIndexOf(requests, f.pr)])}, ${location}` : location;
    lines.push("", `${one ? "" : `${i + 1}. `}[${f.severity}] ${f.title}`, `Where: ${where}`);
    if (f.detail) lines.push("", f.detail);
  });
  lines.push(
    "",
    one
      ? "Make the smallest change that fixes it, run the tests that cover it, and report what you changed."
      : "Make the smallest change that fixes each one, run the tests that cover them, and report what you changed, issue by issue.",
  );
  return lines.filter((l, i, all) => l !== "" || (i > 0 && all[i - 1] !== "")).join("\n");
}

/** The title a fix thread is listed under. */
export function fixTitle(findings: readonly Finding[]): string {
  const t = findings.length === 1 ? `Fix: ${findings[0].title}` : `Fix ${findings.length} review findings`;
  return t.slice(0, 80);
}

/** The findings as Markdown for the clipboard: a header naming the review,
 * then one item per finding with its severity, location, title and detail. */
export function findingsClipboardText(findings: readonly Finding[], review: ReviewOf): string {
  if (findings.length === 0) return "";
  const title = review.title?.trim();
  const lines = [title ? `## Review findings — ${title}` : "## Review findings"];
  if (review.requests.length > 0) lines.push(`Review of ${reviewSubject(review.requests)}.`, "");
  const multi = review.requests.length > 1;
  for (const f of findings) {
    const location = f.file ? ` — \`${f.file}${f.line ? `:${f.line}` : ""}\`` : "";
    const request = multi ? ` — ${requestLabel(review.requests[requestIndexOf(review.requests, f.pr)].url)}` : "";
    lines.push(`- **[${f.severity}]** ${f.title}${location}${request}`);
    if (f.detail) lines.push(...f.detail.split("\n").map((line) => `  ${line}`));
  }
  return lines.join("\n");
}
