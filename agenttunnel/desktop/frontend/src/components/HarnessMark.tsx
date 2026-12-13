const MONOGRAMS: Record<string, string> = {
  codex: "CX",
  opencode: "OC",
  pi: "π",
  commandcode: "CC",
};

/** A harness's small mark, for rails and rows too narrow for its name. */
export function HarnessMark({ harness }: { harness: string }) {
  if (harness === "claude") {
    return (
      <span className="harness-mark claude" aria-hidden="true">
        <svg viewBox="0 0 16 16" width="14" height="14" stroke="currentColor" strokeWidth="1.6" strokeLinecap="round">
          <path d="M8 1.5v13M1.5 8h13M3.4 3.4l9.2 9.2M12.6 3.4l-9.2 9.2" />
        </svg>
      </span>
    );
  }
  return (
    <span className="harness-mark" aria-hidden="true">
      {MONOGRAMS[harness] ?? harness.slice(0, 2).toUpperCase()}
    </span>
  );
}
