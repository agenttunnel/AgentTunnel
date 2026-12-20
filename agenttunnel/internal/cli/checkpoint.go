package cli

import (
	"context"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"

	"github.com/agenttunnel/agenttunnel-go/internal/checkpoint"
	"github.com/agenttunnel/agenttunnel-go/internal/contracts"
	"github.com/agenttunnel/agenttunnel-go/internal/gitdiff"
)

// The checkpoint command is the headless face of the desktop's per-turn
// rewind: list a thread's snapshots, read one turn's changes, and rewind the
// conversation (optionally restoring its files) to a turn.

func init() {
	Register(Command{
		Name:    "checkpoint",
		Summary: "List a thread's turn snapshots, read their changes, and rewind to them",
		Usage:   "agenttunnel checkpoint",
		Subcommands: []Command{
			{Name: "list", Summary: "List a thread's checkpoints", Usage: "agenttunnel checkpoint list <thread>", Run: runCheckpointList},
			{Name: "diff", Summary: "Show one checkpoint's changes", Usage: "agenttunnel checkpoint diff <thread> <turn>", Run: runCheckpointDiff},
			{Name: "rewind", Summary: "Rewind a thread to a turn, optionally restoring its files", Usage: checkpointRewindUsage, Run: runCheckpointRewind},
		},
	})
}

const checkpointRewindUsage = "agenttunnel checkpoint rewind <thread> <turn> [--files]"

// checkpointRow mirrors contracts.Checkpoint, the fields the list shows.
type checkpointRow = contracts.Checkpoint

// rewindResult mirrors transport.RewindResult.
type rewindResult struct {
	OK           bool                      `json:"ok"`
	Turn         int                       `json:"turn"`
	CheckpointID string                    `json:"checkpointId,omitempty"`
	SafetyRef    string                    `json:"safetyRef,omitempty"`
	Prompt       *rewindPrompt             `json:"prompt,omitempty"`
	Restored     *checkpoint.RestoreReport `json:"restoredFiles,omitempty"`
}

type rewindPrompt struct {
	Text   string               `json:"text"`
	Images []contracts.ImageRef `json:"images,omitempty"`
}

// fetchCheckpoints reads one thread's checkpoints.
func fetchCheckpoints(ctx context.Context, c cliCaller, threadID string) ([]checkpointRow, error) {
	var rows []checkpointRow
	if err := c.Call(ctx, "thread.checkpoints", map[string]string{"threadId": threadID}, &rows); err != nil {
		return nil, err
	}
	return rows, nil
}

// runCheckpointList prints a thread's checkpoints, oldest turn first.
func runCheckpointList(ctx context.Context, env *Env, args []string) error {
	row, err := checkpointThreadArg(ctx, env, args, "agenttunnel checkpoint list <thread>")
	if err != nil {
		return err
	}
	c, err := connectReadOnly(ctx, env)
	if err != nil {
		return err
	}
	defer c.Close()
	thread, err := resolveThreadRow(ctx, c, row)
	if err != nil {
		return err
	}
	rows, err := fetchCheckpoints(ctx, c, thread.ID)
	if err != nil {
		return err
	}
	if env.JSON {
		if rows == nil {
			rows = []checkpointRow{}
		}
		return env.PrintJSON(rows)
	}
	if len(rows) == 0 {
		fmt.Fprintf(env.Out, "no checkpoints for thread %s yet; they are taken around each turn\n", thread.ID)
		return nil
	}
	renderCheckpointTable(env.Out, rows)
	return nil
}

func renderCheckpointTable(w io.Writer, rows []checkpointRow) {
	out := make([][]string, 0, len(rows))
	for _, cp := range rows {
		status := "ready"
		if !cp.Ready {
			status = "pending"
			if cp.Error != "" {
				status = "failed"
			}
		}
		out = append(out, []string{
			strconv.Itoa(cp.Turn),
			cp.ID,
			status,
			fmt.Sprintf("%d files, +%d −%d", cp.Files, cp.Additions, cp.Deletions),
			relativeAgo(cp.CapturedAt, time.Now()),
		})
	}
	renderDockerTable(w, []string{"TURN", "CHECKPOINT", "STATUS", "CHANGES", "CAPTURED"}, out)
}

// checkpointThreadArg validates the single thread argument these commands
// take. The thread is resolved by the caller, after connecting.
func checkpointThreadArg(_ context.Context, _ *Env, args []string, usage string) (string, error) {
	if len(args) != 1 || strings.HasPrefix(args[0], "-") {
		return "", usageError("usage: %s", usage)
	}
	return args[0], nil
}

// matchCheckpoint resolves a turn number (as printed by `checkpoint list`) to
// its checkpoint row.
func matchCheckpoint(rows []checkpointRow, turnArg string) (checkpointRow, error) {
	turn, err := strconv.Atoi(strings.TrimSpace(turnArg))
	if err != nil {
		return checkpointRow{}, usageError("turn must be a number, got %q", turnArg)
	}
	for _, cp := range rows {
		if cp.Turn == turn {
			return cp, nil
		}
	}
	return checkpointRow{}, fmt.Errorf("no checkpoint for turn %d; run `agenttunnel checkpoint list <thread>` to see them", turn)
}

// runCheckpointDiff prints one turn's changes (baseline → result).
func runCheckpointDiff(ctx context.Context, env *Env, args []string) error {
	const usage = "agenttunnel checkpoint diff <thread> <turn>"
	if len(args) != 2 || strings.HasPrefix(args[0], "-") {
		return usageError("usage: %s", usage)
	}
	c, err := connectReadOnly(ctx, env)
	if err != nil {
		return err
	}
	defer c.Close()
	thread, err := resolveThreadRow(ctx, c, args[0])
	if err != nil {
		return err
	}
	rows, err := fetchCheckpoints(ctx, c, thread.ID)
	if err != nil {
		return err
	}
	cp, err := matchCheckpoint(rows, args[1])
	if err != nil {
		return err
	}
	var diff gitdiff.Diff
	if err := c.Call(ctx, "thread.checkpoint.diff", map[string]string{
		"threadId": thread.ID, "checkpointId": cp.ID,
	}, &diff); err != nil {
		return err
	}
	if env.JSON {
		return env.PrintJSON(diff)
	}
	if diff.Empty || strings.TrimSpace(diff.Raw) == "" {
		fmt.Fprintf(env.Out, "turn %d changed nothing\n", cp.Turn)
		return nil
	}
	fmt.Fprint(env.Out, diff.Raw)
	if !strings.HasSuffix(diff.Raw, "\n") {
		fmt.Fprintln(env.Out)
	}
	return nil
}

// runCheckpointRewind rewinds a thread to a turn. --files also restores the
// worktree to that turn's baseline; the pre-rewind files stay at the safety
// ref the reply names.
func runCheckpointRewind(ctx context.Context, env *Env, args []string) error {
	var threadRef, turnArg string
	restoreFiles := false
	for _, arg := range args {
		switch {
		case arg == "--files":
			if restoreFiles {
				return usageError("--files is given twice (usage: %s)", checkpointRewindUsage)
			}
			restoreFiles = true
		case strings.HasPrefix(arg, "-"):
			return usageError("unknown flag %q (usage: %s)", arg, checkpointRewindUsage)
		case threadRef == "":
			threadRef = arg
		case turnArg == "":
			turnArg = arg
		default:
			return usageError("usage: %s", checkpointRewindUsage)
		}
	}
	if threadRef == "" || turnArg == "" {
		return usageError("usage: %s", checkpointRewindUsage)
	}
	c, err := connectReadOnly(ctx, env)
	if err != nil {
		return err
	}
	defer c.Close()
	thread, err := resolveThreadRow(ctx, c, threadRef)
	if err != nil {
		return err
	}
	rows, err := fetchCheckpoints(ctx, c, thread.ID)
	if err != nil {
		return err
	}
	cp, err := matchCheckpoint(rows, turnArg)
	if err != nil {
		return err
	}
	var res rewindResult
	if err := c.Call(ctx, "thread.rewind", map[string]any{
		"threadId": thread.ID, "toMessageId": cp.AnchorMessageID, "restoreFiles": restoreFiles,
	}, &res); err != nil {
		return err
	}
	if env.JSON {
		return env.PrintJSON(res)
	}
	fmt.Fprintln(env.Out, rewindNoticeLine(res))
	return nil
}

// rewindNoticeLine is the one-line receipt a rewind leaves, mirroring the
// desktop's notice.
func rewindNoticeLine(res rewindResult) string {
	line := fmt.Sprintf("rewound to turn %d", res.Turn)
	if res.SafetyRef == "" {
		return line + " (conversation only)"
	}
	count := 0
	if res.Restored != nil {
		count = len(res.Restored.Restored) + len(res.Restored.Deleted)
	}
	if res.Restored != nil && res.Restored.Truncated {
		line += "; files restored"
	} else {
		line += fmt.Sprintf("; %d %s restored", count, map[bool]string{true: "file", false: "files"}[count == 1])
	}
	return line + "; files from before the rewind are kept at " + res.SafetyRef
}
