package cli

import (
	"context"
	"strings"
)

// The pipeline move leaves: `agenttunnel advance` hands a thread's output to
// the next pipeline stage and `agenttunnel return` sends text back to the
// stage before it. They drive the same RPCs the desktop's pipeline buttons
// use, so a terminal thread and a desktop thread stay interchangeable.

func init() {
	Register(Command{
		Name:    "advance",
		Summary: "Hand a thread's output to the next pipeline stage",
		Usage:   "agenttunnel advance <thread> [note] [--mode plan|implement]",
		Run:     runAdvance,
	})
	Register(Command{
		Name:    "return",
		Summary: "Send text back to the pipeline stage before a thread",
		Usage:   "agenttunnel return <thread> <text>",
		Run:     runReturn,
	})
}

// parsePipelineArgs splits the positional arguments from the flags the
// pipeline commands take. At least want positionals are required; the words
// past them are free text — the note of an advance, the text of a return —
// so neither needs quoting. The mode flag must name plan or implement, and
// only advance accepts it.
func parsePipelineArgs(usage string, args []string, want int, withMode bool) (pos []string, mode string, err error) {
	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch {
		case withMode && (arg == "--mode" || strings.HasPrefix(arg, "--mode=")):
			value, next, err := usageFlagValue(args, i, "--mode")
			if err != nil {
				return nil, "", err
			}
			mode, i = value, next
		case strings.HasPrefix(arg, "-"):
			return nil, "", usageError("unknown flag %q (usage: %s)", arg, usage)
		default:
			pos = append(pos, arg)
		}
	}
	if len(pos) < want {
		return nil, "", usageError("usage: %s", usage)
	}
	if mode != "" && mode != "plan" && mode != "implement" {
		return nil, "", usageError("unknown mode %q (want plan or implement)", mode)
	}
	return pos, mode, nil
}

func runAdvance(ctx context.Context, env *Env, args []string) error {
	const usage = "agenttunnel advance <thread> [note] [--mode plan|implement]"
	pos, mode, err := parsePipelineArgs(usage, args, 1, true)
	if err != nil {
		return err
	}
	note := strings.Join(pos[1:], " ")
	c, err := connectReadOnly(ctx, env)
	if err != nil {
		return err
	}
	defer c.Close()
	return renderAdvance(ctx, env, c, pos[0], note, mode)
}

func runReturn(ctx context.Context, env *Env, args []string) error {
	const usage = "agenttunnel return <thread> <text>"
	pos, _, err := parsePipelineArgs(usage, args, 2, false)
	if err != nil {
		return err
	}
	c, err := connectReadOnly(ctx, env)
	if err != nil {
		return err
	}
	defer c.Close()
	return renderReturn(ctx, env, c, pos[0], strings.Join(pos[1:], " "))
}

// pipelineOutcome is what a terminal pipeline move prints: the stage the
// text went to, whether it was created, and whether a running turn there was
// steered instead.
type pipelineOutcome struct {
	ThreadID string `json:"threadId"`
	Stage    string `json:"stage"`
	Note     string `json:"note,omitempty"`
	Text     string `json:"text,omitempty"`
	Mode     string `json:"mode,omitempty"`
	Created  bool   `json:"created"`
	Steered  bool   `json:"steered"`
}

// renderAdvance resolves the thread and hands its output to the next stage.
func renderAdvance(ctx context.Context, env *Env, c cliCaller, ref, note, mode string) error {
	row, err := resolveThreadRow(ctx, c, ref)
	if err != nil {
		return err
	}
	var res pipelineReply
	params := map[string]any{"threadId": row.ID}
	if note != "" {
		params["note"] = note
	}
	if mode != "" {
		params["mode"] = mode
	}
	if err := c.Call(ctx, "pipeline.advance", params, &res); err != nil {
		return err
	}
	if env.JSON {
		return env.PrintJSON(pipelineOutcome{ThreadID: res.ThreadID, Stage: "next", Note: note, Mode: mode, Created: res.Created, Steered: res.Steered})
	}
	env.Out.Write([]byte(advanceLabel(row, res) + "\n"))
	return nil
}

// renderReturn sends text back to the stage before the thread.
func renderReturn(ctx context.Context, env *Env, c cliCaller, ref, text string) error {
	row, err := resolveThreadRow(ctx, c, ref)
	if err != nil {
		return err
	}
	var res pipelineReply
	params := map[string]any{"threadId": row.ID, "text": text}
	if err := c.Call(ctx, "pipeline.return", params, &res); err != nil {
		return err
	}
	if env.JSON {
		return env.PrintJSON(pipelineOutcome{ThreadID: res.ThreadID, Stage: "previous", Text: text, Created: res.Created, Steered: res.Steered})
	}
	env.Out.Write([]byte(returnLabel(row, res) + "\n"))
	return nil
}

// advanceLabel words the advance for a person reading the terminal.
func advanceLabel(row threadListRow, res pipelineReply) string {
	label := "advanced " + threadRefText(threadRef{ID: row.ID, Title: row.Title}) + " to " + res.ThreadID
	switch {
	case res.Created:
		label += " (a new stage, opened and started)"
	case res.Steered:
		label += " (its running turn was steered)"
	default:
		label += " (a new turn started)"
	}
	return label
}

// returnLabel words a return for a person reading the terminal.
func returnLabel(row threadListRow, res pipelineReply) string {
	label := "sent it back to " + res.ThreadID
	if res.Steered {
		label += " (its running turn was steered)"
	}
	return label
}
