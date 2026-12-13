/** A `! command` message as the daemon records it: a fenced block holding
 * `$ command` and the output, then a status line (see shellMessage in
 * internal/transport/shellcmd.go). */
export type ShellMessage = { command: string; output: string };

/** Splits a shell message into its command and output; null when the text is
 * not in that shape. The log keeps one `$ ` line, so a multi-line command
 * reads back as its first line. */
export function parseShellMessage(text: string): ShellMessage | null {
  const lines = text.split("\n");
  const open = /^(`{3,})sh$/.exec(lines[0] ?? "");
  // Fence, body, closing fence, status.
  if (!open || lines.length < 4 || lines[lines.length - 2] !== open[1]) return null;
  const body = lines.slice(1, -2);
  if (!body[0]?.startsWith("$ ")) return null;
  return { command: body[0].slice(2), output: body.slice(1).join("\n") };
}

/** The composer line that reruns a shell message: "! command". */
export function shellRecall(text: string): string | null {
  const parsed = parseShellMessage(text);
  return parsed && parsed.command ? `!${parsed.command}` : null;
}
