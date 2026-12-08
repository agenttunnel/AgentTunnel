// The issues a review agent reports. The agent writes them as one JSON array in
// a ```findings fence (see the interview prompt); the review view lifts them out
// of the transcript so each can be handed to a thread. Nothing else about a
// review is parsed: the prose around the fence is shown as written.

export type Severity = "high" | "medium" | "low" | "nit";

export type Finding = {
  /** Same issue, same key: a later pass that repeats a finding replaces it. */
  key: string;
  severity: Severity;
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
        const key = `${file}:${line}:${title.toLowerCase()}`;
        byKey.set(key, {
          key,
          severity: severityOf(r.severity),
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

export type ReviewOf = { url: string; branch: string; base: string; title?: string };

/** The brief a fix thread starts from, for one finding or a group handed to
 * the same thread. Self-contained: the thread has not read the review, so it
 * names the review it came from. */
export function fixTask(findings: readonly Finding[], review: ReviewOf): string {
  const subject = review.url || `branch ${review.branch}`;
  const one = findings.length === 1;
  const lines = [
    one
      ? `Resolve this issue found while reviewing ${subject} (branch ${review.branch}, compared with ${review.base}).`
      : `Resolve these ${findings.length} issues found while reviewing ${subject} (branch ${review.branch}, compared with ${review.base}).`,
    review.title ? `They come from the review thread "${review.title}".` : "",
  ];
  findings.forEach((f, i) => {
    const where = f.file ? `${f.file}${f.line ? `:${f.line}` : ""}` : "the change as a whole";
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
