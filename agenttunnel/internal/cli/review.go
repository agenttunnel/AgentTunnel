package cli

import (
	"context"
	"fmt"
	"strconv"
	"strings"
)

// The review leaves: open a pull or merge request on a thread, read the
// branch it reviews, and hand findings to a fix thread. They drive the same
// RPCs the desktop's review workspace does, so a review opened from the
// terminal continues on the desktop and back.

func init() {
	Register(Command{
		Name:    "review",
		Summary: "Open, read and fix pull-request reviews on a thread",
		Usage:   "agenttunnel review open <thread> <url>… | agenttunnel review branch <thread> | agenttunnel review fix <thread>",
		Subcommands: []Command{
			{
				Name:    "open",
				Summary: "Open one or more pull/merge requests for review on a thread",
				Usage:   "agenttunnel review open <thread> <url>… [--prompt <text>] [--reviewers <n>] [--no-start]",
				Run:     runReviewOpen,
			},
			{
				Name:    "branch",
				Summary: "Show the branch a review thread reads, against its base",
				Usage:   "agenttunnel review branch <thread> [--json]",
				Run:     runReviewBranch,
			},
			{
				Name:    "fix",
				Summary: "Hand review findings to a fix thread",
				Usage:   "agenttunnel review fix <thread> --task <text> --title <text> [--kind subthread|thread|build] --finding <key>=<title>…",
				Run:     runReviewFix,
			},
		},
	})
}

func runReviewOpen(ctx context.Context, env *Env, args []string) error {
	const usage = "agenttunnel review open <thread> <url>… [--prompt <text>] [--reviewers <n>] [--no-start]"
	ref, urls, prompt, reviewers, start, err := parseReviewOpenArgs(usage, args)
	if err != nil {
		return err
	}
	c, err := connectReadOnly(ctx, env)
	if err != nil {
		return err
	}
	defer c.Close()
	return renderReviewOpen(ctx, env, c, ref, urls, prompt, reviewers, start)
}

// parseReviewOpenArgs reads the thread, one or more links, and the flags.
func parseReviewOpenArgs(usage string, args []string) (thread string, urls []string, prompt string, reviewers int, start bool, err error) {
	reviewers, prompt, start = 1, tuiInterviewOpener, true
	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch {
		case arg == "--prompt" || strings.HasPrefix(arg, "--prompt="):
			prompt, i, err = usageFlagValue(args, i, "--prompt")
			if err != nil {
				return "", nil, "", 0, false, err
			}
		case arg == "--reviewers" || strings.HasPrefix(arg, "--reviewers="):
			var value string
			value, i, err = usageFlagValue(args, i, "--reviewers")
			if err != nil {
				return "", nil, "", 0, false, err
			}
			n, parseErr := strconv.Atoi(value)
			if parseErr != nil || n < 1 || n > 4 {
				return "", nil, "", 0, false, usageError("--reviewers takes 1 to 4")
			}
			reviewers = n
		case arg == "--no-start":
			start = false
		case strings.HasPrefix(arg, "-"):
			return "", nil, "", 0, false, usageError("unknown flag %q (usage: %s)", arg, usage)
		case thread == "":
			thread = arg
		default:
			urls = append(urls, arg)
		}
	}
	if thread == "" || len(urls) == 0 {
		return "", nil, "", 0, false, usageError("usage: %s", usage)
	}
	return thread, urls, prompt, reviewers, start, nil
}

// renderReviewOpen turns the thread into a PR interview and opens the links.
// The order is load-bearing: solo before the interview (the decider requires
// it), the interview before the open (reviewPrecheck requires the mode), the
// open before the named thread's own first turn (an open refuses a thread
// with a message). The daemon starts a batch's sibling threads itself, with
// the prompt as their opening turn.
func renderReviewOpen(ctx context.Context, env *Env, c cliCaller, ref string, urls []string, prompt string, reviewers int, start bool) error {
	row, err := resolveThreadRow(ctx, c, ref)
	if err != nil {
		return err
	}
	var st tuiThreadState
	if err := c.Call(ctx, "thread.get", map[string]string{"threadId": row.ID}, &st); err != nil {
		return err
	}
	if st.SoloRuntime == nil {
		rt, err := tuiDefaultSoloRuntime(ctx, c)
		if err != nil {
			return err
		}
		params := map[string]any{"threadId": row.ID, "harness": rt.Harness, "model": rt.Model, "variant": rt.Variant}
		if err := c.Call(ctx, "thread.setSolo", params, nil); err != nil {
			return err
		}
	}
	interview := map[string]any{"threadId": row.ID, "enabled": true}
	if reviewers > 1 {
		interview["agents"] = reviewers
	}
	if err := c.Call(ctx, "thread.setInterview", interview, nil); err != nil {
		return err
	}
	opened := []string{string(row.ID)}
	if len(urls) == 1 {
		if err := c.Call(ctx, "review.open", map[string]any{"threadId": row.ID, "url": urls[0]}, nil); err != nil {
			return err
		}
	} else {
		var res struct {
			ThreadIDs []string `json:"threadIds"`
		}
		params := map[string]any{"threadId": row.ID, "urls": urls, "prompt": prompt}
		if err := c.Call(ctx, "review.openMany", params, &res); err != nil {
			return err
		}
		opened = res.ThreadIDs
	}
	if start && prompt != "" {
		if err := c.Call(ctx, "thread.turn.start", runTurnStartParams{ThreadID: string(row.ID), Text: prompt, Detach: true}, nil); err != nil {
			return err
		}
	}
	if env.JSON {
		return env.PrintJSON(map[string]any{"threadIds": opened, "urls": urls, "started": start && prompt != ""})
	}
	label := "opened " + strconv.Itoa(len(opened)) + " review"
	if len(opened) > 1 {
		label += "s: " + strings.Join(shortThreadIDs(opened), ", ")
	} else {
		label += " on " + shortThreadID(opened[0])
	}
	if start && prompt != "" {
		label += " (interview started)"
	}
	fmt.Fprintln(env.Out, label)
	return nil
}

func shortThreadIDs(ids []string) []string {
	out := make([]string, len(ids))
	for i, id := range ids {
		out[i] = shortThreadID(id)
	}
	return out
}

func runReviewBranch(ctx context.Context, env *Env, args []string) error {
	const usage = "agenttunnel review branch <thread> [--json]"
	if len(args) < 1 || args[0] == "" || strings.HasPrefix(args[0], "-") {
		return usageError("usage: %s", usage)
	}
	c, err := connectReadOnly(ctx, env)
	if err != nil {
		return err
	}
	defer c.Close()
	return renderReviewBranch(ctx, env, c, args[0])
}

// renderReviewBranch prints the branch a review reads against its base, and
// under --json the diff with it.
func renderReviewBranch(ctx context.Context, env *Env, c cliCaller, ref string) error {
	row, err := resolveThreadRow(ctx, c, ref)
	if err != nil {
		return err
	}
	var branch tuiReviewBranchWire
	if err := c.Call(ctx, "review.branch", map[string]string{"threadId": row.ID}, &branch); err != nil {
		return err
	}
	if env.JSON {
		return env.PrintJSON(branch)
	}
	field := fieldWriter(env.Out)
	field("Thread", threadRefText(threadRef{ID: row.ID, Title: row.Title}))
	field("Branch", branch.Branch)
	field("Base", branch.Base)
	field("URL", usageDash(branch.URL))
	return nil
}

func runReviewFix(ctx context.Context, env *Env, args []string) error {
	const usage = "agenttunnel review fix <thread> --task <text> --title <text> [--kind subthread|thread|build] --finding <key>=<title>…"
	ref, task, title, kind, findings, err := parseReviewFixArgs(usage, args)
	if err != nil {
		return err
	}
	c, err := connectReadOnly(ctx, env)
	if err != nil {
		return err
	}
	defer c.Close()
	return renderReviewFix(ctx, env, c, ref, task, title, kind, findings)
}

// parseReviewFixArgs reads the fix: the thread, the task and title, the
// optional kind, and the findings as key=title pairs.
func parseReviewFixArgs(usage string, args []string) (thread string, task, title, kind string, findings []tuiReviewFindingWire, err error) {
	if len(args) < 1 || args[0] == "" || strings.HasPrefix(args[0], "-") {
		return "", "", "", "", nil, usageError("usage: %s", usage)
	}
	thread = args[0]
	for i := 1; i < len(args); i++ {
		arg := args[i]
		switch {
		case arg == "--task" || strings.HasPrefix(arg, "--task="):
			task, i, err = usageFlagValue(args, i, "--task")
			if err != nil {
				return "", "", "", "", nil, err
			}
		case arg == "--title" || strings.HasPrefix(arg, "--title="):
			title, i, err = usageFlagValue(args, i, "--title")
			if err != nil {
				return "", "", "", "", nil, err
			}
		case arg == "--kind" || strings.HasPrefix(arg, "--kind="):
			kind, i, err = usageFlagValue(args, i, "--kind")
			if err != nil {
				return "", "", "", "", nil, err
			}
		case arg == "--finding" || strings.HasPrefix(arg, "--finding="):
			var value string
			value, i, err = usageFlagValue(args, i, "--finding")
			if err != nil {
				return "", "", "", "", nil, err
			}
			key, name, found := strings.Cut(value, "=")
			if !found || key == "" || name == "" {
				return "", "", "", "", nil, usageError("--finding takes <key>=<title>")
			}
			findings = append(findings, tuiReviewFindingWire{Key: key, Title: name})
		default:
			return "", "", "", "", nil, usageError("unknown argument %q (usage: %s)", arg, usage)
		}
	}
	if strings.TrimSpace(task) == "" {
		return "", "", "", "", nil, usageError("--task is required")
	}
	if strings.TrimSpace(title) == "" {
		return "", "", "", "", nil, usageError("--title is required")
	}
	if kind == "" {
		kind = "thread"
	}
	if kind != "subthread" && kind != "thread" && kind != "build" {
		return "", "", "", "", nil, usageError("unknown fix kind %q (want subthread, thread or build)", kind)
	}
	return thread, task, title, kind, findings, nil
}

// renderReviewFix hands findings to one piece of work and records which went
// where, so the review and the fix link to each other.
func renderReviewFix(ctx context.Context, env *Env, c cliCaller, ref, task, title, kind string, findings []tuiReviewFindingWire) error {
	row, err := resolveThreadRow(ctx, c, ref)
	if err != nil {
		return err
	}
	var res struct {
		ThreadID string `json:"threadId"`
	}
	params := map[string]any{
		"threadId": row.ID, "task": task, "title": title, "kind": kind, "findings": findings,
	}
	if err := c.Call(ctx, "review.fix", params, &res); err != nil {
		return err
	}
	if env.JSON {
		return env.PrintJSON(map[string]any{"threadId": res.ThreadID, "kind": kind, "findings": len(findings)})
	}
	fmt.Fprintf(env.Out, "fix %s started for %s findings\n", shortThreadID(res.ThreadID), strconv.Itoa(len(findings)))
	return nil
}
