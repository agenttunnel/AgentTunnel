package cli

import (
	"context"
	"fmt"
	"io"
	"os"
	"strings"
)

// The knowledge, deliverables and notes leaves: what the desktop's Knowledge
// and Deliverables pages drive — the whole graph, one node's body and links,
// the deliverables list, and the notes turn that files a meeting's minutes as
// requirements.

func init() {
	Register(Command{
		Name:    "knowledge",
		Summary: "List the knowledge graph's nodes, or show one node",
		Usage:   "agenttunnel knowledge [query] | agenttunnel knowledge node <id> [--json]",
		Run:     runKnowledge,
	})
	Register(Command{
		Name:    "deliverables",
		Summary: "List the markdown files agents filed as deliverables",
		Usage:   "agenttunnel deliverables [--project <id>] [--json]",
		Run:     runDeliverables,
	})
	Register(Command{
		Name:    "notes",
		Summary: "Turn meeting minutes into a thread that files requirements",
		Usage:   "agenttunnel notes [<file>] [--project <id>] [--title <text>] [--json]",
		Run:     runNotes,
	})
}

// runKnowledge lists the graph, filtered by a substring, or shows one node.
func runKnowledge(ctx context.Context, env *Env, args []string) error {
	const usage = "agenttunnel knowledge [query] | agenttunnel knowledge node <id> [--json]"
	if len(args) > 0 && args[0] == "node" {
		if len(args) < 2 || len(args) > 3 || strings.HasPrefix(args[1], "-") {
			return usageError("usage: agenttunnel knowledge node <id> [--json]")
		}
		c, err := connectReadOnly(ctx, env)
		if err != nil {
			return err
		}
		defer c.Close()
		return renderKnowledgeNode(ctx, env, c, args[1])
	}
	for _, arg := range args {
		if strings.HasPrefix(arg, "-") {
			return usageError("unknown flag %q (usage: %s)", arg, usage)
		}
	}
	c, err := connectReadOnly(ctx, env)
	if err != nil {
		return err
	}
	defer c.Close()
	return renderKnowledgeList(ctx, env, c, strings.Join(args, " "))
}

// renderKnowledgeList prints every node with a substring filter over the
// id, kind and title.
func renderKnowledgeList(ctx context.Context, env *Env, c cliCaller, query string) error {
	var graph tuiKnowledgeGraphWire
	if err := c.Call(ctx, "knowledge.graph", nil, &graph); err != nil {
		return err
	}
	if env.JSON {
		matches := knowledgeMatches(graph.Nodes, query)
		return env.PrintJSON(matches)
	}
	rows, _ := tuiKnowledgeRows(graph, nil)
	var out []string
	for _, row := range rows {
		if row == nil {
			continue
		}
		out = append(out, row.plain())
	}
	listed := strings.Join(out, "\n")
	if query != "" {
		var filtered []string
		for _, line := range strings.Split(listed, "\n") {
			if strings.Contains(strings.ToLower(line), strings.ToLower(query)) {
				filtered = append(filtered, line)
			}
		}
		if len(filtered) == 0 {
			fmt.Fprintln(env.Out, "no matching knowledge")
			return nil
		}
		listed = strings.Join(filtered, "\n")
	}
	fmt.Fprintln(env.Out, listed)
	return nil
}

// knowledgeMatches filters the nodes by the query.
func knowledgeMatches(nodes []knowledgeNodeWire, query string) []knowledgeNodeWire {
	if query == "" {
		return nodes
	}
	var out []knowledgeNodeWire
	for _, n := range nodes {
		hay := strings.ToLower(n.ID + " " + n.Kind + " " + n.Title)
		if strings.Contains(hay, strings.ToLower(query)) {
			out = append(out, n)
		}
	}
	return out
}

// renderKnowledgeNode prints one node's body and the links touching it.
func renderKnowledgeNode(ctx context.Context, env *Env, c cliCaller, id string) error {
	var view struct {
		Node  knowledgeNodeWire   `json:"node"`
		Edges []knowledgeEdgeWire `json:"edges"`
	}
	if err := c.Call(ctx, "knowledge.node", map[string]string{"id": id}, &view); err != nil {
		return err
	}
	if env.JSON {
		return env.PrintJSON(view)
	}
	n := view.Node
	fmt.Fprintf(env.Out, "%s [%s] %s\n", n.ID, n.Kind, n.Title)
	var where []string
	if n.ProjectID != "" {
		where = append(where, "project "+n.ProjectID)
	}
	if n.ThreadID != "" {
		where = append(where, "thread "+n.ThreadID)
	}
	if len(where) > 0 {
		fmt.Fprintf(env.Out, "(%s)\n", strings.Join(where, ", "))
	}
	if strings.TrimSpace(n.Body) != "" {
		fmt.Fprintf(env.Out, "\n%s\n", strings.TrimRight(n.Body, "\n"))
	}
	if len(view.Edges) == 0 {
		return nil
	}
	fmt.Fprintln(env.Out, "\nLinks:")
	for _, e := range view.Edges {
		switch n.ID {
		case e.From:
			fmt.Fprintf(env.Out, "  -> %s %s\n", e.Rel, e.To)
		case e.To:
			fmt.Fprintf(env.Out, "  <- %s %s\n", e.Rel, e.From)
		}
	}
	return nil
}

func runDeliverables(ctx context.Context, env *Env, args []string) error {
	const usage = "agenttunnel deliverables [--project <id>] [--json]"
	project := ""
	for i := 0; i < len(args); i++ {
		switch arg := args[i]; {
		case arg == "--project" || strings.HasPrefix(arg, "--project="):
			value, next, err := usageFlagValue(args, i, "--project")
			if err != nil {
				return err
			}
			project, i = value, next
		default:
			return usageError("unknown argument %q (usage: %s)", arg, usage)
		}
	}
	c, err := connectReadOnly(ctx, env)
	if err != nil {
		return err
	}
	defer c.Close()
	return renderDeliverables(ctx, env, c, project)
}

// renderDeliverables lists the deliverables, filtered by project when given.
func renderDeliverables(ctx context.Context, env *Env, c cliCaller, project string) error {
	var list tuiDeliverablesWire
	if err := c.Call(ctx, "deliverable.list", nil, &list); err != nil {
		return err
	}
	if project != "" {
		var kept []tuiDeliverableWire
		for _, d := range list.Deliverables {
			if d.ProjectID == project {
				kept = append(kept, d)
			}
		}
		list.Deliverables = kept
	}
	if env.JSON {
		return env.PrintJSON(list.Deliverables)
	}
	rows, _ := tuiDeliverablesRows(list.Deliverables)
	for _, row := range rows {
		if row != nil {
			fmt.Fprintln(env.Out, row.plain())
		}
	}
	return nil
}

func runNotes(ctx context.Context, env *Env, args []string) error {
	const usage = "agenttunnel notes [<file>] [--project <id>] [--title <text>] [--json]"
	project, title, file := "", "", []string{}
	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch {
		case arg == "--project" || strings.HasPrefix(arg, "--project="):
			value, next, err := usageFlagValue(args, i, "--project")
			if err != nil {
				return err
			}
			project, i = value, next
		case arg == "--title" || strings.HasPrefix(arg, "--title="):
			value, next, err := usageFlagValue(args, i, "--title")
			if err != nil {
				return err
			}
			title, i = value, next
		default:
			file = append(file, arg)
		}
	}
	if len(file) > 1 {
		return usageError("usage: %s", usage)
	}
	text, err := readNotes(file)
	if err != nil {
		return err
	}
	c, err := connectReadOnly(ctx, env)
	if err != nil {
		return err
	}
	defer c.Close()
	return renderNotes(ctx, env, c, project, title, text)
}

// readNotes reads the minutes from one file, or all of stdin.
func readNotes(file []string) (string, error) {
	var (
		data []byte
		err  error
	)
	switch len(file) {
	case 0:
		data, err = io.ReadAll(os.Stdin)
	case 1:
		data, err = os.ReadFile(file[0])
	}
	if err != nil {
		return "", err
	}
	return strings.TrimRight(string(data), "\n"), nil
}

// renderNotes starts the notes thread from the minutes.
func renderNotes(ctx context.Context, env *Env, c cliCaller, project, title, text string) error {
	if strings.TrimSpace(text) == "" {
		return usageError("the notes are empty: there is nothing to turn into requirements")
	}
	var res struct {
		ThreadID string `json:"threadId"`
		NodeID   string `json:"nodeId"`
	}
	params := map[string]string{"projectId": project, "title": title, "text": text}
	if err := c.Call(ctx, "notes.start", params, &res); err != nil {
		return err
	}
	if env.JSON {
		return env.PrintJSON(res)
	}
	fmt.Fprintf(env.Out, "notes thread %s started (minutes filed as %s)\n", res.ThreadID, res.NodeID)
	return nil
}
