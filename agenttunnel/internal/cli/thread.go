package cli

import (
	"context"
	"fmt"
	"sort"
	"strconv"
	"strings"
)

// The thread knob leaves: the same per-thread settings the desktop's thread
// panel drives — the ralph loop, the lead count, the status report period,
// and the models auto mode may switch the thread between. Each is one RPC
// with the thread resolved from a ps-style reference.

func init() {
	Register(Command{
		Name:    "ralph",
		Summary: "Turn a solo thread's ralph loop on or off",
		Usage:   "agenttunnel ralph <thread> <on|off>",
		Run:     runRalph,
	})
	Register(Command{
		Name:    "leads",
		Summary: "Set how many orchestrators lead a thread's turns",
		Usage:   "agenttunnel leads <thread> <n>",
		Run:     runLeads,
	})
	Register(Command{
		Name:    "statusperiod",
		Summary: "Set how often a running turn reports status (off to disable)",
		Usage:   "agenttunnel statusperiod <thread> <seconds|off>",
		Run:     runStatusPeriod,
	})
	Register(Command{
		Name:    "automodels",
		Summary: "Set the models auto mode may switch a thread between",
		Usage:   "agenttunnel automodels <thread> [--set <harness>=<model,…>] [--clear]",
		Run:     runAutoModels,
	})
}

// parseThreadArg reads the leading thread reference and returns it with the
// args that follow.
func parseThreadArg(usage string, args []string) (ref string, rest []string, err error) {
	i := 0
	for ; i < len(args); i++ {
		if strings.HasPrefix(args[i], "-") {
			break
		}
	}
	if i == 0 {
		return "", nil, usageError("usage: %s", usage)
	}
	return args[0], args[1:i], nil
}

func runRalph(ctx context.Context, env *Env, args []string) error {
	const usage = "agenttunnel ralph <thread> <on|off>"
	ref, rest, err := parseThreadArg(usage, args)
	if err != nil {
		return err
	}
	if len(rest) != 1 || (rest[0] != "on" && rest[0] != "off") {
		return usageError("usage: %s", usage)
	}
	c, err := connectReadOnly(ctx, env)
	if err != nil {
		return err
	}
	defer c.Close()
	return renderRalph(ctx, env, c, ref, rest[0] == "on")
}

// renderRalph sets the ralph loop and reports the new state.
func renderRalph(ctx context.Context, env *Env, c cliCaller, ref string, on bool) error {
	row, err := resolveThreadRow(ctx, c, ref)
	if err != nil {
		return err
	}
	if err := c.Call(ctx, "thread.setRalph", map[string]any{"threadId": row.ID, "enabled": on}, nil); err != nil {
		return err
	}
	if env.JSON {
		return env.PrintJSON(map[string]any{"threadId": row.ID, "ralph": on})
	}
	fmt.Fprintf(env.Out, "ralph loop %s for %s\n", tuiOnOff(on), threadRefText(threadRef{ID: row.ID, Title: row.Title}))
	return nil
}

func runLeads(ctx context.Context, env *Env, args []string) error {
	const usage = "agenttunnel leads <thread> <n>"
	ref, rest, err := parseThreadArg(usage, args)
	if err != nil {
		return err
	}
	if len(rest) != 1 {
		return usageError("usage: %s", usage)
	}
	n, err := strconv.Atoi(rest[0])
	if err != nil || n < 1 {
		return usageError("the lead count is a number from 1 up (usage: %s)", usage)
	}
	c, err := connectReadOnly(ctx, env)
	if err != nil {
		return err
	}
	defer c.Close()
	return renderLeads(ctx, env, c, ref, n)
}

// renderLeads sets the lead count and reports the new state.
func renderLeads(ctx context.Context, env *Env, c cliCaller, ref string, count int) error {
	row, err := resolveThreadRow(ctx, c, ref)
	if err != nil {
		return err
	}
	if err := c.Call(ctx, "thread.setLeads", map[string]any{"threadId": row.ID, "count": count}, nil); err != nil {
		return err
	}
	if env.JSON {
		return env.PrintJSON(map[string]any{"threadId": row.ID, "leads": count})
	}
	fmt.Fprintf(env.Out, "%d leads will run the next turn of %s\n", count, threadRefText(threadRef{ID: row.ID, Title: row.Title}))
	return nil
}

func runStatusPeriod(ctx context.Context, env *Env, args []string) error {
	const usage = "agenttunnel statusperiod <thread> <seconds|off>"
	ref, rest, err := parseThreadArg(usage, args)
	if err != nil {
		return err
	}
	if len(rest) != 1 {
		return usageError("usage: %s", usage)
	}
	v := strings.ToLower(rest[0])
	seconds := 0
	if v != "off" && v != "none" {
		n, parseErr := strconv.Atoi(v)
		if parseErr != nil || n < 0 {
			return usageError("the period is a number of seconds, or off (usage: %s)", usage)
		}
		if n > 86400 {
			return usageError("the period is at most a day: 86400 seconds")
		}
		seconds = n
	}
	c, err := connectReadOnly(ctx, env)
	if err != nil {
		return err
	}
	defer c.Close()
	return renderStatusPeriod(ctx, env, c, ref, seconds)
}

// renderStatusPeriod sets the report period and reports the new state.
func renderStatusPeriod(ctx context.Context, env *Env, c cliCaller, ref string, seconds int) error {
	row, err := resolveThreadRow(ctx, c, ref)
	if err != nil {
		return err
	}
	if err := c.Call(ctx, "thread.setStatusPeriod", map[string]any{"threadId": row.ID, "seconds": seconds}, nil); err != nil {
		return err
	}
	if env.JSON {
		return env.PrintJSON(map[string]any{"threadId": row.ID, "statusPeriodSeconds": seconds})
	}
	if seconds == 0 {
		fmt.Fprintf(env.Out, "status reports off for %s\n", threadRefText(threadRef{ID: row.ID, Title: row.Title}))
		return nil
	}
	fmt.Fprintf(env.Out, "%s will report status every %ds\n", threadRefText(threadRef{ID: row.ID, Title: row.Title}), seconds)
	return nil
}

// autoModelsSet is one --set flag's harness and its models.
type autoModelsSet struct {
	harness string
	models  []string
}

func runAutoModels(ctx context.Context, env *Env, args []string) error {
	const usage = "agenttunnel automodels <thread> [--set <harness>=<model,…>] [--clear]"
	ref, _, err := parseThreadArg(usage, args)
	if err != nil {
		return err
	}
	var sets []autoModelsSet
	clear := false
	for i := 1; i < len(args); i++ {
		arg := args[i]
		switch {
		case arg == "--clear":
			clear = true
		case arg == "--set" || strings.HasPrefix(arg, "--set="):
			value, next, err := usageFlagValue(args, i, "--set")
			if err != nil {
				return err
			}
			i = next
			harness, list, found := strings.Cut(value, "=")
			if !found || strings.TrimSpace(harness) == "" {
				return usageError("--set takes <harness>=<model,…> (usage: %s)", usage)
			}
			var models []string
			for _, m := range strings.Split(list, ",") {
				if m = strings.TrimSpace(m); m != "" {
					models = append(models, m)
				}
			}
			sets = append(sets, autoModelsSet{harness: strings.TrimSpace(harness), models: models})
		default:
			return usageError("unknown argument %q (usage: %s)", arg, usage)
		}
	}
	if clear && len(sets) > 0 {
		return usageError("--clear replaces the whole allowlist, so it cannot combine with --set")
	}
	c, err := connectReadOnly(ctx, env)
	if err != nil {
		return err
	}
	defer c.Close()
	return renderAutoModels(ctx, env, c, ref, sets, clear)
}

// renderAutoModels shapes the thread's own auto-mode allowlist. With no flags
// it prints what is approved now; --clear empties the list (the thread then
// inherits the environment's); each --set replaces one harness's entry, with
// the map read first so the other harnesses' entries survive the whole-map
// replace on the wire.
func renderAutoModels(ctx context.Context, env *Env, c cliCaller, ref string, sets []autoModelsSet, clear bool) error {
	row, err := resolveThreadRow(ctx, c, ref)
	if err != nil {
		return err
	}
	models := map[string][]string{}
	if !clear {
		// Both the bare read and the --set path need the thread's current
		// allowlist: the bare one to print it, the set one to merge into it.
		st, err := fetchTuiThreadState(ctx, c, row.ID)
		if err != nil {
			return err
		}
		for h, ms := range st.AutoApprovedModels {
			models[h] = append([]string(nil), ms...)
		}
	}
	for _, set := range sets {
		models[set.harness] = set.models
	}
	if clear || len(sets) > 0 {
		if err := c.Call(ctx, "thread.setAutoApprovedModels", map[string]any{"threadId": row.ID, "models": models}, nil); err != nil {
			return err
		}
	}
	if env.JSON {
		return env.PrintJSON(map[string]any{"threadId": row.ID, "autoApprovedModels": models})
	}
	label := threadRefText(threadRef{ID: row.ID, Title: row.Title})
	if len(models) == 0 {
		fmt.Fprintf(env.Out, "no models auto-approved for %s: it inherits the environment's\n", label)
		return nil
	}
	fmt.Fprintf(env.Out, "auto-approved models for %s:\n", label)
	harnesses := make([]string, 0, len(models))
	for h := range models {
		harnesses = append(harnesses, h)
	}
	sort.Strings(harnesses)
	for _, h := range harnesses {
		if len(models[h]) == 0 {
			fmt.Fprintf(env.Out, "  %s: (none)\n", h)
			continue
		}
		fmt.Fprintf(env.Out, "  %s: %s\n", h, strings.Join(models[h], ", "))
	}
	return nil
}
