package cli

import (
	"context"
	"fmt"
	"strings"
)

// The context leaves: read a thread's shared context, add or remove an entry
// in it, and read the environment's inherited context. The same RPCs the
// desktop's context panels drive.

func init() {
	Register(Command{
		Name:    "context",
		Summary: "Read and edit a thread's shared context, and the environment's inherited one",
		Usage:   "agenttunnel context <thread> [key] | agenttunnel context set <thread> <key> <value> | agenttunnel context rm <thread> <key> <index> | agenttunnel context inherited [--json]",
		Run:     runContext,
	})
}

// runContext dispatches the context forms. The verb-less form is the primary
// read — a thread's keys, or one key's entries — so the verbs are detected
// here rather than living a subcommand deeper.
func runContext(ctx context.Context, env *Env, args []string) error {
	if len(args) == 0 {
		return usageError("usage: agenttunnel context <thread> [key] | agenttunnel context set <thread> <key> <value> | agenttunnel context rm <thread> <key> <index> | agenttunnel context inherited [--json]")
	}
	var err error
	switch args[0] {
	case "set":
		err = runContextSet(ctx, env, args[1:])
	case "rm":
		err = runContextRemove(ctx, env, args[1:])
	case "inherited":
		err = runContextInherited(ctx, env, args[1:])
	default:
		err = runContextList(ctx, env, args)
	}
	return err
}

// runContextList lists a thread's keys, or one key's entries.
func runContextList(ctx context.Context, env *Env, args []string) error {
	const usage = "agenttunnel context <thread> [key]"
	if len(args) < 1 || len(args) > 2 || strings.HasPrefix(args[0], "-") {
		return usageError("usage: %s", usage)
	}
	c, err := connectReadOnly(ctx, env)
	if err != nil {
		return err
	}
	defer c.Close()
	return renderContextList(ctx, env, c, args[0], pick(args, 1))
}

func pick(args []string, i int) string {
	if i < len(args) {
		return args[i]
	}
	return ""
}

func runContextSet(ctx context.Context, env *Env, args []string) error {
	const usage = "agenttunnel context set <thread> <key> <value>"
	if len(args) != 3 || strings.HasPrefix(args[0], "-") {
		return usageError("usage: %s", usage)
	}
	c, err := connectReadOnly(ctx, env)
	if err != nil {
		return err
	}
	defer c.Close()
	return renderContextSet(ctx, env, c, args[0], args[1], args[2])
}

func runContextRemove(ctx context.Context, env *Env, args []string) error {
	const usage = "agenttunnel context rm <thread> <key> <index>"
	if len(args) != 3 || strings.HasPrefix(args[0], "-") {
		return usageError("usage: %s", usage)
	}
	index, err := parseIndex(args[2], usage)
	if err != nil {
		return err
	}
	c, err := connectReadOnly(ctx, env)
	if err != nil {
		return err
	}
	defer c.Close()
	return renderContextRemove(ctx, env, c, args[0], args[1], index)
}

func runContextInherited(ctx context.Context, env *Env, args []string) error {
	const usage = "agenttunnel context inherited [--json]"
	for _, arg := range args {
		if arg != "--json" {
			return usageError("unknown argument %q (usage: %s)", arg, usage)
		}
	}
	c, err := connectReadOnly(ctx, env)
	if err != nil {
		return err
	}
	defer c.Close()
	return renderContextInherited(ctx, env, c)
}

// renderContextList prints a thread's context: each key with its entries, or
// the one key asked for.
func renderContextList(ctx context.Context, env *Env, c cliCaller, ref, only string) error {
	row, err := resolveThreadRow(ctx, c, ref)
	if err != nil {
		return err
	}
	var res struct {
		Keys []tuiContextKeyWire `json:"keys"`
	}
	if err := c.Call(ctx, "thread.context.get", map[string]string{"threadId": row.ID}, &res); err != nil {
		return err
	}
	if env.JSON {
		if only != "" {
			for _, k := range res.Keys {
				if k.Key == only {
					return env.PrintJSON(k)
				}
			}
			return fmt.Errorf("no context key %q on %s", only, row.ID)
		}
		return env.PrintJSON(res.Keys)
	}
	if only != "" {
		for _, k := range res.Keys {
			if k.Key == only {
				writeContextKey(env.Out, k)
				return nil
			}
		}
		return fmt.Errorf("no context key %q on %s", only, row.ID)
	}
	if len(res.Keys) == 0 {
		fmt.Fprintf(env.Out, "no shared context on %s\n", threadRefText(threadRef{ID: row.ID, Title: row.Title}))
		return nil
	}
	for _, k := range res.Keys {
		writeContextKey(env.Out, k)
	}
	return nil
}

func writeContextKey(w interface{ Write([]byte) (int, error) }, k tuiContextKeyWire) {
	card := ""
	if k.Card {
		card = "  (shared card)"
	}
	fmt.Fprintf(w, "%s%s\n", k.Key, card)
	for _, e := range k.Entries {
		fmt.Fprintf(w, "  %d  %-8s %s\n", e.Index, e.Author, firstLine(e.Value))
	}
}

// renderContextSet appends an entry to a key, reading the key's current
// length first so the insert lands at its end.
func renderContextSet(ctx context.Context, env *Env, c cliCaller, ref, key, value string) error {
	if strings.TrimSpace(value) == "" {
		return usageError("the value is empty: an empty entry would be a delete")
	}
	row, err := resolveThreadRow(ctx, c, ref)
	if err != nil {
		return err
	}
	var res struct {
		Keys []tuiContextKeyWire `json:"keys"`
	}
	if err := c.Call(ctx, "thread.context.get", map[string]string{"threadId": row.ID}, &res); err != nil {
		return err
	}
	index := 0
	for _, k := range res.Keys {
		if k.Key == key {
			index = len(k.Entries)
		}
	}
	params := map[string]any{"threadId": row.ID, "key": key, "index": index, "value": value}
	if err := c.Call(ctx, "thread.context.entry.insert", params, nil); err != nil {
		return err
	}
	if env.JSON {
		return env.PrintJSON(map[string]any{"threadId": row.ID, "key": key, "index": index})
	}
	fmt.Fprintf(env.Out, "added to %s of %s at %d\n", key, threadRefText(threadRef{ID: row.ID, Title: row.Title}), index)
	return nil
}

// renderContextRemove removes one entry by its index.
func renderContextRemove(ctx context.Context, env *Env, c cliCaller, ref, key string, index int) error {
	row, err := resolveThreadRow(ctx, c, ref)
	if err != nil {
		return err
	}
	params := map[string]any{"threadId": row.ID, "key": key, "index": index}
	if err := c.Call(ctx, "thread.context.entry.delete", params, nil); err != nil {
		return err
	}
	if env.JSON {
		return env.PrintJSON(map[string]any{"threadId": row.ID, "key": key, "index": index})
	}
	fmt.Fprintf(env.Out, "removed %s[%d] from %s\n", key, index, threadRefText(threadRef{ID: row.ID, Title: row.Title}))
	return nil
}

// renderContextInherited prints the environment's guide, log, improvements
// and rules.
func renderContextInherited(ctx context.Context, env *Env, c cliCaller) error {
	var inh tuiInheritedWire
	if err := c.Call(ctx, "context.inherited.get", nil, &inh); err != nil {
		return err
	}
	if env.JSON {
		return env.PrintJSON(inh)
	}
	field := fieldWriter(env.Out)
	field("Directory", inh.Dir)
	for _, block := range []struct {
		name, body string
	}{{"Guide", inh.Guide}, {"Log", inh.Log}, {"Improvements", inh.Improvements}} {
		if strings.TrimSpace(block.body) == "" {
			field(block.name, "(empty)")
			continue
		}
		fmt.Fprintf(env.Out, "\n%s:\n%s\n", block.name, strings.TrimRight(block.body, "\n"))
	}
	if len(inh.Rules) == 0 {
		fmt.Fprintln(env.Out, "\nRules: <none>")
		return nil
	}
	fmt.Fprintln(env.Out, "\nRules:")
	for _, rule := range inh.Rules {
		fmt.Fprintf(env.Out, "  %s: %s\n", rule.Name, firstLine(rule.Body))
	}
	return nil
}

// parseIndex reads a small non-negative integer.
func parseIndex(raw, usage string) (int, error) {
	var index int
	if _, err := fmt.Sscanf(raw, "%d", &index); err != nil || index < 0 || fmt.Sprint(index) != raw {
		return 0, usageError("the index is a number from 0 up (usage: %s)", usage)
	}
	return index, nil
}
