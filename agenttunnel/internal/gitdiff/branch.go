package gitdiff

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"time"
)

// BranchView is a checked-out branch seen as a pull request: what it adds on
// top of the default branch it would merge into.
type BranchView struct {
	// Branch is the checked-out branch; Base is the remote ref it is compared
	// with, e.g. "origin/main".
	Branch string
	Base   string
	// Fetched is false when Branch was not asked to fetch or the fetch failed;
	// Base is then whatever the clone last saw.
	Fetched bool
	// Commits is the branch's own history, newest first, one line each.
	Commits []string
	// Stat is `git diff --stat` for the branch against the merge base.
	Stat string
	// Diff is the three-dot diff, clipped to the byte budget given to Branch.
	Diff    string
	Clipped bool
}

const fetchTimeout = 45 * time.Second

// maxCommits bounds the commit list a long-lived branch would otherwise pour
// into a prompt.
const maxCommits = 60

// Branch reads the branch checked out in workdir as a pull request against
// the remote default branch. With refresh it fetches that branch first so
// "main" means the latest main, and tolerates a failed fetch (offline, no
// credentials) by comparing with the last fetched copy. An error means there is nothing to
// review: not a repository, no remote default branch, or no changes.
func Branch(ctx context.Context, workdir string, maxDiffBytes int, refresh bool) (BranchView, error) {
	var v BranchView
	branch, err := run(ctx, workdir, "rev-parse", "--abbrev-ref", "HEAD")
	if err != nil {
		return v, err
	}
	v.Branch = strings.TrimSpace(branch)

	name := defaultBranch(ctx, workdir)
	if name == "" {
		return v, errors.New("origin has no default branch to compare with")
	}
	v.Fetched = refresh && fetch(ctx, workdir, name) == nil
	v.Base = "origin/" + name
	if _, err := run(ctx, workdir, "rev-parse", "--verify", "--quiet", v.Base); err != nil {
		return v, fmt.Errorf("%s is not available locally and could not be fetched", v.Base)
	}

	span := v.Base + "...HEAD"
	diff, err := run(ctx, workdir, "diff", "--no-color", "--no-ext-diff", span)
	if err != nil {
		return v, err
	}
	if strings.TrimSpace(diff) == "" {
		return v, fmt.Errorf("%s has no changes against %s", v.Branch, v.Base)
	}
	if maxDiffBytes > 0 && len(diff) > maxDiffBytes {
		diff, v.Clipped = clipAtLine(diff, maxDiffBytes), true
	}
	v.Diff = diff
	v.Stat, _ = run(ctx, workdir, "diff", "--no-color", "--stat=120", span)
	log, _ := run(ctx, workdir, "log", "--no-color", fmt.Sprintf("--max-count=%d", maxCommits), "--format=%h %an: %s", v.Base+"..HEAD")
	v.Commits = strings.Split(strings.TrimSpace(log), "\n")
	if len(v.Commits) == 1 && v.Commits[0] == "" {
		v.Commits = nil
	}
	return v, nil
}

// defaultBranch names origin's default branch: what origin/HEAD points at,
// else main or master when the clone knows them. Empty when none is found.
func defaultBranch(ctx context.Context, workdir string) string {
	if out, err := run(ctx, workdir, "symbolic-ref", "--quiet", "--short", "refs/remotes/origin/HEAD"); err == nil {
		if n := strings.TrimPrefix(strings.TrimSpace(out), "origin/"); n != "" {
			return n
		}
	}
	for _, n := range []string{"main", "master"} {
		if _, err := run(ctx, workdir, "rev-parse", "--verify", "--quiet", "refs/remotes/origin/"+n); err == nil {
			return n
		}
	}
	return ""
}

// fetch refreshes one remote branch without ever prompting for credentials.
func fetch(ctx context.Context, workdir, branch string) error {
	ctx, cancel := context.WithTimeout(ctx, fetchTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", "-C", workdir, "fetch", "--quiet", "origin", branch)
	cmd.Env = append(cmd.Environ(), "GIT_TERMINAL_PROMPT=0")
	return cmd.Run()
}

// clipAtLine cuts text to at most max bytes, ending on a whole line.
func clipAtLine(text string, max int) string {
	if len(text) <= max {
		return text
	}
	cut := strings.LastIndexByte(text[:max], '\n')
	if cut < 0 {
		return text[:max]
	}
	return text[:cut+1]
}
