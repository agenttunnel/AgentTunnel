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
	// Stat is `git diff --stat` for the working tree against the merge base.
	Stat string
	// Diff is the working tree against the merge base, clipped to the byte budget given to Branch.
	Diff    string
	Clipped bool
}

const fetchTimeout = 45 * time.Second

// maxCommits bounds the commit list a long-lived branch would otherwise pour
// into a prompt.
const maxCommits = 60

// Branch reads the branch checked out in workdir as a pull request against
// the remote branch base, or the remote default branch when base is empty. With
// refresh it fetches that branch first so "main" means the latest main, and
// tolerates a failed fetch (offline, no credentials) by comparing with the last
// fetched copy. An error means there is nothing to review: not a repository, no
// remote base branch, or no changes.
func Branch(ctx context.Context, workdir, base string, maxDiffBytes int, refresh bool) (BranchView, error) {
	v, err := resolveBranch(ctx, workdir, base, refresh)
	if err != nil {
		return v, err
	}
	span, err := mergeBase(ctx, workdir, v.Base)
	if err != nil {
		return v, err
	}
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

// maxBranchDiffBytes bounds the diff the review view receives, since every
// line travels over the socket as an object. Clipped says the cut happened.
const maxBranchDiffBytes = 2 << 20

// BranchDiff is what the review view shows: the branch in workdir against the
// merge base with the remote branch base (the default branch when empty), as
// the same line-addressable diff the review tab renders. It reads what is
// already fetched and never touches the network. The raw text is dropped: the
// parsed lines already carry it.
func BranchDiff(ctx context.Context, workdir, base string) (BranchView, Diff, error) {
	v, err := resolveBranch(ctx, workdir, base, false)
	if err != nil {
		return v, Diff{}, err
	}
	span, err := mergeBase(ctx, workdir, v.Base)
	if err != nil {
		return v, Diff{}, err
	}
	out, err := run(ctx, workdir, "diff", "--no-color", "--no-ext-diff", span)
	if err != nil {
		return v, Diff{}, err
	}
	if len(out) > maxBranchDiffBytes {
		out, v.Clipped = clipAtLine(out, maxBranchDiffBytes), true
	}
	d := ParseDiff(out)
	d.Raw = ""
	return v, d, nil
}

// mergeBase is where the branch left base. Diffing the working tree against it
// covers the branch's commits and its uncommitted edits to tracked files, so a
// build that has not committed yet still reads as its change. A clean checkout
// (a fetched pull request) diffs exactly like base...HEAD.
func mergeBase(ctx context.Context, workdir, base string) (string, error) {
	out, err := run(ctx, workdir, "merge-base", base, "HEAD")
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(out), nil
}

// resolveBranch names the checked-out branch and the remote ref it is compared
// with, fetching that ref first when refresh is set.
func resolveBranch(ctx context.Context, workdir, base string, refresh bool) (BranchView, error) {
	var v BranchView
	branch, err := run(ctx, workdir, "rev-parse", "--abbrev-ref", "HEAD")
	if err != nil {
		return v, err
	}
	v.Branch = strings.TrimSpace(branch)

	name := strings.TrimPrefix(base, "origin/")
	if name == "" {
		name = defaultBranch(ctx, workdir)
	}
	if name == "" {
		return v, errors.New("origin has no default branch to compare with")
	}
	v.Fetched = refresh && fetch(ctx, workdir, name) == nil
	v.Base = "origin/" + name
	if _, err := run(ctx, workdir, "rev-parse", "--verify", "--quiet", v.Base); err != nil {
		return v, fmt.Errorf("%s is not available locally and could not be fetched", v.Base)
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
