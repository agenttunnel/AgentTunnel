// What a folded turn shows in place of its response: the answer's opening line,
// how many messages it hides, and how long the turn ran. Pure, so the summary
// can be tested without rendering the transcript.

import { formatDuration } from "./toolCalls";

type TurnMessage = { author: string; text: string; at: string };

/** The lead's own reply: the turn's answer, set as prose rather than a log row. */
export function isAnswerAuthor(author: string): boolean {
  return author === "orchestrator" || author === "solo" || author === "plan";
}

export type FoldSummary = {
  /** The answer's first line, markdown marks removed. Empty when the turn has no text. */
  preview: string;
  count: number;
  /** "2m 10s", or "" when the timestamps do not give a span. */
  duration: string;
};

/** Longest preview kept; CSS ellipsizes to the width actually available. */
const PREVIEW_CHARS = 200;

/** The first line with text, without the heading, quote, list and emphasis
 * marks that would read as noise in a one-line row. */
function firstLine(text: string): string {
  for (const raw of text.split("\n")) {
    const line = raw
      .replace(/^\s*(?:#{1,6}\s+|>\s*|[-*+]\s+|\d+[.)]\s+)/, "")
      .replace(/[*_`]/g, "")
      .trim();
    if (line && !line.startsWith("```")) return line.slice(0, PREVIEW_CHARS);
  }
  return "";
}

/** Summarizes a turn's response (the messages after its prompt) for the fold row.
 * `promptAt` is the prompt's timestamp: the turn ran until its last message. */
export function foldSummary(promptAt: string, response: TurnMessage[]): FoldSummary {
  let source: TurnMessage | undefined;
  for (let i = response.length - 1; i >= 0; i--) {
    if (isAnswerAuthor(response[i].author)) {
      source = response[i];
      break;
    }
  }
  source ??= response[response.length - 1];
  const span = response.length ? Date.parse(response[response.length - 1].at) - Date.parse(promptAt) : NaN;
  return {
    preview: source ? firstLine(source.text) : "",
    count: response.length,
    duration: span > 0 ? formatDuration(span) : "",
  };
}
