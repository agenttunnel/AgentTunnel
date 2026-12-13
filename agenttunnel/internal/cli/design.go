package cli

import (
	"context"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/agenttunnel/agenttunnel-go/internal/contracts"
)

// The design and plan leaves: set a thread's designer or plan panel, and save
// an edited design or plan into it. The save RPCs refuse to touch a thread
// whose turn is running, so a hand edit can never be overwritten by the
// designer or planner mid-turn.

func init() {
	Register(Command{
		Name:    "design",
		Summary: "Set or save a thread's design",
		Usage:   "agenttunnel design set <thread> [off|<harness> [model]] | agenttunnel design save <thread> [<file>]",
		Subcommands: []Command{
			{
				Name:    "set",
				Summary: "Set or clear the thread's design runtime",
				Usage:   "agenttunnel design set <thread> [off|<harness> [model]]",
				Run:     runDesignSet,
			},
			{
				Name:    "save",
				Summary: "Save an edited design into the thread",
				Usage:   "agenttunnel design save <thread> [<file>]",
				Run:     runDesignSave,
			},
		},
	})
	Register(Command{
		Name:    "plan",
		Summary: "Set or save a thread's plan",
		Usage:   "agenttunnel plan set <thread> [off|<harness> [model]] | agenttunnel plan save <thread> [<file>]",
		Subcommands: []Command{
			{
				Name:    "set",
				Summary: "Set or clear the thread's plan panel",
				Usage:   "agenttunnel plan set <thread> [off|<harness> [model]]",
				Run:     runPlanSet,
			},
			{
				Name:    "save",
				Summary: "Save an edited plan into the thread",
				Usage:   "agenttunnel plan save <thread> [<file>]",
				Run:     runPlanSave,
			},
		},
	})
}

// parseRuntimeLeafArgs reads "<thread> [off|<harness> [model]]": the thread
// reference plus either nothing (read the current runtime), "off", or a
// harness with optional model words. A modification was asked for when off
// is set or the harness is not empty.
func parseRuntimeLeafArgs(usage string, args []string) (thread string, rt contracts.LeadRuntime, off bool, err error) {
	if len(args) < 1 || args[0] == "" || strings.HasPrefix(args[0], "-") {
		return "", contracts.LeadRuntime{}, false, usageError("usage: %s", usage)
	}
	thread, rest := args[0], args[1:]
	if len(rest) == 0 {
		return thread, contracts.LeadRuntime{}, false, nil
	}
	if rest[0] == "off" {
		if len(rest) > 1 {
			return "", contracts.LeadRuntime{}, false, usageError("off takes no other words (usage: %s)", usage)
		}
		return thread, contracts.LeadRuntime{}, true, nil
	}
	return thread, contracts.LeadRuntime{
		Harness: contracts.Harness(rest[0]),
		Model:   strings.Join(rest[1:], " "),
	}, false, nil
}

func runDesignSet(ctx context.Context, env *Env, args []string) error {
	const usage = "agenttunnel design set <thread> [off|<harness> [model]]"
	thread, rt, off, err := parseRuntimeLeafArgs(usage, args)
	if err != nil {
		return err
	}
	c, err := connectReadOnly(ctx, env)
	if err != nil {
		return err
	}
	defer c.Close()
	return renderDesignSet(ctx, env, c, thread, rt, off)
}

func runPlanSet(ctx context.Context, env *Env, args []string) error {
	const usage = "agenttunnel plan set <thread> [off|<harness> [model]]"
	thread, rt, off, err := parseRuntimeLeafArgs(usage, args)
	if err != nil {
		return err
	}
	c, err := connectReadOnly(ctx, env)
	if err != nil {
		return err
	}
	defer c.Close()
	return renderPlanSet(ctx, env, c, thread, rt, off)
}

// renderDesignSet sets or clears the designer, or prints the current one
// when no runtime was given.
func renderDesignSet(ctx context.Context, env *Env, c cliCaller, ref string, rt contracts.LeadRuntime, off bool) error {
	row, err := resolveThreadRow(ctx, c, ref)
	if err != nil {
		return err
	}
	if !off && rt.Harness == "" {
		var wire tuiDesignWire
		if err := c.Call(ctx, "thread.get", map[string]string{"threadId": row.ID}, &wire); err == nil {
			if current := wire.DesignRuntime; current != nil {
				fmt.Fprintf(env.Out, "%s designs on %s\n", threadRefText(threadRef{ID: row.ID, Title: row.Title}), tuiRuntime(string(current.Harness), current.Model, current.Variant))
				return nil
			}
		}
		fmt.Fprintf(env.Out, "no designer on %s: set one with `agenttunnel design set <thread> <harness> [model]`\n", threadRefText(threadRef{ID: row.ID, Title: row.Title}))
		return nil
	}
	params := map[string]any{"threadId": row.ID, "harness": rt.Harness, "model": rt.Model, "variant": rt.Variant}
	if err := c.Call(ctx, "thread.setDesign", params, nil); err != nil {
		return err
	}
	if env.JSON {
		return env.PrintJSON(map[string]any{"threadId": row.ID, "designRuntime": rtOrOff(rt)})
	}
	if rt.Harness == "" {
		fmt.Fprintf(env.Out, "design mode off: the orchestrator team runs %s's next turn\n", row.ID)
		return nil
	}
	fmt.Fprintf(env.Out, "design mode on: %s drafts %s's next turn\n", tuiRuntime(string(rt.Harness), rt.Model, rt.Variant), row.ID)
	return nil
}

// renderPlanSet sets or clears the plan panel, or prints it when no runtime
// was given.
func renderPlanSet(ctx context.Context, env *Env, c cliCaller, ref string, rt contracts.LeadRuntime, off bool) error {
	row, err := resolveThreadRow(ctx, c, ref)
	if err != nil {
		return err
	}
	if !off && rt.Harness == "" {
		var wire tuiDesignWire
		if err := c.Call(ctx, "thread.get", map[string]string{"threadId": row.ID}, &wire); err == nil {
			if len(wire.PlanRuntimes) > 0 {
				labels := make([]string, 0, len(wire.PlanRuntimes))
				for _, p := range wire.PlanRuntimes {
					labels = append(labels, tuiRuntime(string(p.Harness), p.Model, p.Variant))
				}
				fmt.Fprintf(env.Out, "%s plans on %s\n", threadRefText(threadRef{ID: row.ID, Title: row.Title}), strings.Join(labels, ", "))
				return nil
			}
		}
		fmt.Fprintf(env.Out, "no planners on %s: set one with `agenttunnel plan set <thread> <harness> [model]`\n", threadRefText(threadRef{ID: row.ID, Title: row.Title}))
		return nil
	}
	runtimes := []contracts.LeadRuntime{rt}
	if rt.Harness == "" {
		runtimes = nil
	}
	params := map[string]any{"threadId": row.ID, "runtimes": runtimes}
	if err := c.Call(ctx, "thread.setPlan", params, nil); err != nil {
		return err
	}
	if env.JSON {
		return env.PrintJSON(map[string]any{"threadId": row.ID, "planRuntimes": runtimes})
	}
	if rt.Harness == "" {
		fmt.Fprintf(env.Out, "plan mode off: the orchestrator team runs %s's next turn\n", row.ID)
		return nil
	}
	fmt.Fprintf(env.Out, "plan mode on: %s drafts %s's next plan\n", tuiRuntime(string(rt.Harness), rt.Model, rt.Variant), row.ID)
	return nil
}

// rtOrOff is a runtime that serializes as null when it is empty, so the
// JSON form reads "no designer" rather than three empty strings.
func rtOrOff(rt contracts.LeadRuntime) *contracts.LeadRuntime {
	if rt.Harness == "" {
		return nil
	}
	return &rt
}

// readDesignInput reads the text to save: one file's contents, or all of
// stdin when no file is named.
func readDesignInput(args []string) (string, error) {
	var (
		data []byte
		err  error
	)
	switch len(args) {
	case 0:
		data, err = io.ReadAll(os.Stdin)
	case 1:
		data, err = os.ReadFile(args[0])
	default:
		return "", usageError("usage: agenttunnel <design|plan> save <thread> [<file>]")
	}
	if err != nil {
		return "", err
	}
	return strings.TrimRight(string(data), "\n"), nil
}

func runDesignSave(ctx context.Context, env *Env, args []string) error {
	const usage = "agenttunnel design save <thread> [<file>]"
	thread, file, err := parseSaveArgs(usage, args)
	if err != nil {
		return err
	}
	text, err := readDesignInput(file)
	if err != nil {
		return err
	}
	c, err := connectReadOnly(ctx, env)
	if err != nil {
		return err
	}
	defer c.Close()
	return renderDesignSave(ctx, env, c, thread, text)
}

func runPlanSave(ctx context.Context, env *Env, args []string) error {
	const usage = "agenttunnel plan save <thread> [<file>]"
	thread, file, err := parseSaveArgs(usage, args)
	if err != nil {
		return err
	}
	text, err := readDesignInput(file)
	if err != nil {
		return err
	}
	c, err := connectReadOnly(ctx, env)
	if err != nil {
		return err
	}
	defer c.Close()
	return renderPlanSave(ctx, env, c, thread, text)
}

// parseSaveArgs splits "<thread> [<file>]".
func parseSaveArgs(usage string, args []string) (thread string, file []string, err error) {
	if len(args) < 1 || args[0] == "" || strings.HasPrefix(args[0], "-") {
		return "", nil, usageError("usage: %s", usage)
	}
	return args[0], args[1:], nil
}

// renderDesignSave writes an edited design into the thread. The daemon
// refuses it while the designer's turn runs.
func renderDesignSave(ctx context.Context, env *Env, c cliCaller, ref, text string) error {
	row, err := resolveThreadRow(ctx, c, ref)
	if err != nil {
		return err
	}
	if strings.TrimSpace(text) == "" {
		return usageError("the design is empty: a save with no text would be a delete")
	}
	if err := c.Call(ctx, "design.save", map[string]string{"threadId": row.ID, "design": text}, nil); err != nil {
		return err
	}
	if env.JSON {
		return env.PrintJSON(map[string]any{"threadId": row.ID, "bytes": len(text)})
	}
	fmt.Fprintf(env.Out, "saved the design of %s (%d characters)\n", threadRefText(threadRef{ID: row.ID, Title: row.Title}), len([]rune(text)))
	return nil
}

// renderPlanSave writes an edited plan into the thread. The daemon refuses
// it while a turn runs.
func renderPlanSave(ctx context.Context, env *Env, c cliCaller, ref, text string) error {
	row, err := resolveThreadRow(ctx, c, ref)
	if err != nil {
		return err
	}
	if strings.TrimSpace(text) == "" {
		return usageError("the plan is empty: a save with no text would be a delete")
	}
	if err := c.Call(ctx, "plan.save", map[string]string{"threadId": row.ID, "plan": text}, nil); err != nil {
		return err
	}
	if env.JSON {
		return env.PrintJSON(map[string]any{"threadId": row.ID, "bytes": len(text)})
	}
	fmt.Fprintf(env.Out, "saved the plan of %s (%d characters)\n", threadRefText(threadRef{ID: row.ID, Title: row.Title}), len([]rune(text)))
	return nil
}
