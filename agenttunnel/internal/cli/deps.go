package cli

import (
	"context"
	"fmt"
	"strings"

	"github.com/agenttunnel/agenttunnel-go/internal/deps"
)

// The deps leaf: the forge-CLI probe the desktop's settings page runs — the
// same answer the daemon's PR tab relies on, printed for the terminal.

func init() {
	Register(Command{
		Name:    "deps",
		Summary: "Probe the forge CLIs the daemon relies on (gh, glab)",
		Usage:   "agenttunnel deps [--json]",
		Run:     runDeps,
	})
}

func runDeps(ctx context.Context, env *Env, args []string) error {
	for _, arg := range args {
		if arg != "--json" {
			return usageError("unknown argument %q (usage: agenttunnel deps [--json])", arg)
		}
	}
	c, err := connectReadOnly(ctx, env)
	if err != nil {
		return err
	}
	defer c.Close()
	return renderDeps(ctx, env, c)
}

// renderDeps prints the probe table: each required CLI's status and version
// against the minimum the daemon's flags rely on.
func renderDeps(ctx context.Context, env *Env, c cliCaller) error {
	var tools []deps.Tool
	if err := c.Call(ctx, "deps.check", nil, &tools); err != nil {
		return err
	}
	if env.JSON {
		return env.PrintJSON(tools)
	}
	if len(tools) == 0 {
		fmt.Fprintln(env.Out, "no required CLIs reported")
		return nil
	}
	rows := make([][]string, 0, len(tools))
	for _, tool := range tools {
		version := "-"
		if tool.Version != "" {
			version = tool.Version
		}
		if strings.HasSuffix(string(tool.Status), "outdated") || tool.Status == deps.StatusOK {
			version = fmt.Sprintf("%s (min %s)", version, tool.MinVersion)
		}
		rows = append(rows, []string{tool.Name, string(tool.Status), version})
	}
	renderDockerTable(env.Out, []string{"NAME", "STATUS", "VERSION"}, rows)
	return nil
}
