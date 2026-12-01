package gitdiff

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// gitIn runs git in dir with a fixed identity and returns its trimmed output.
func gitIn(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.com", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.com")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func writeFile(t *testing.T, dir, name, text string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

// remoteWithClone returns a clone whose origin has main with one commit.
func remoteWithClone(t *testing.T) (origin, clone string) {
	t.Helper()
	root := t.TempDir()
	origin = filepath.Join(root, "origin.git")
	clone = filepath.Join(root, "clone")
	gitIn(t, root, "init", "-q", "--bare", "-b", "main", origin)
	gitIn(t, root, "clone", "-q", origin, clone)
	gitIn(t, clone, "checkout", "-q", "-b", "main")
	writeFile(t, clone, "a.txt", "one\n")
	gitIn(t, clone, "add", "a.txt")
	gitIn(t, clone, "commit", "-q", "-m", "base")
	gitIn(t, clone, "push", "-q", "-u", "origin", "main")
	return origin, clone
}

// A branch reads as a PR against the latest origin/main: the fetch brings in
// main's new commits, and the diff holds only the branch's own work.
func TestBranchComparesWithFetchedDefaultBranch(t *testing.T) {
	origin, clone := remoteWithClone(t)
	gitIn(t, clone, "checkout", "-q", "-b", "feature")
	writeFile(t, clone, "b.txt", "feature work\n")
	gitIn(t, clone, "add", "b.txt")
	gitIn(t, clone, "commit", "-q", "-m", "add b")

	// Someone else lands a commit on main after the branch was cut.
	other := filepath.Join(t.TempDir(), "other")
	gitIn(t, filepath.Dir(other), "clone", "-q", origin, other)
	writeFile(t, other, "c.txt", "main moved\n")
	gitIn(t, other, "add", "c.txt")
	gitIn(t, other, "commit", "-q", "-m", "main moves")
	gitIn(t, other, "push", "-q", "origin", "main")

	v, err := Branch(context.Background(), clone, "", 1<<20, true)
	if err != nil {
		t.Fatal(err)
	}
	if v.Branch != "feature" || v.Base != "origin/main" || !v.Fetched {
		t.Fatalf("view = %+v", v)
	}
	if !strings.Contains(v.Diff, "b.txt") || strings.Contains(v.Diff, "c.txt") {
		t.Fatalf("diff should hold the branch's change only:\n%s", v.Diff)
	}
	if len(v.Commits) != 1 || !strings.HasSuffix(v.Commits[0], "t: add b") {
		t.Fatalf("commits = %q", v.Commits)
	}
	if !strings.Contains(v.Stat, "b.txt") {
		t.Fatalf("stat = %q", v.Stat)
	}
	// The fetch really moved origin/main forward.
	if got := gitIn(t, clone, "log", "-1", "--format=%s", "origin/main"); got != "main moves" {
		t.Fatalf("origin/main tip = %q", got)
	}
}

func TestBranchWithoutRefreshLeavesBaseAlone(t *testing.T) {
	_, clone := remoteWithClone(t)
	gitIn(t, clone, "checkout", "-q", "-b", "feature")
	writeFile(t, clone, "b.txt", "x\n")
	gitIn(t, clone, "add", "b.txt")
	gitIn(t, clone, "commit", "-q", "-m", "add b")
	v, err := Branch(context.Background(), clone, "", 1<<20, false)
	if err != nil {
		t.Fatal(err)
	}
	if v.Fetched {
		t.Fatal("a view that was not asked to fetch must not claim it did")
	}
}

func TestBranchClipsALargeDiffAtALineBoundary(t *testing.T) {
	_, clone := remoteWithClone(t)
	gitIn(t, clone, "checkout", "-q", "-b", "feature")
	writeFile(t, clone, "big.txt", strings.Repeat("line of text\n", 500))
	gitIn(t, clone, "add", "big.txt")
	gitIn(t, clone, "commit", "-q", "-m", "big")
	v, err := Branch(context.Background(), clone, "", 300, false)
	if err != nil {
		t.Fatal(err)
	}
	if !v.Clipped || len(v.Diff) > 300 || !strings.HasSuffix(v.Diff, "\n") {
		t.Fatalf("clipped=%v len=%d diff=%q", v.Clipped, len(v.Diff), v.Diff)
	}
}

func TestBranchWithNothingToReviewIsAnError(t *testing.T) {
	_, clone := remoteWithClone(t)
	if _, err := Branch(context.Background(), clone, "", 1<<20, false); err == nil || !strings.Contains(err.Error(), "no changes") {
		t.Fatalf("a branch equal to main should say it has no changes, got %v", err)
	}
	if _, err := Branch(context.Background(), t.TempDir(), "", 1<<20, false); err == nil {
		t.Fatal("a directory that is not a repository should fail")
	}
}

// A branch is read against the base it was given, not always the default one:
// a PR targeting "release" holds only what it adds on top of release.
func TestBranchAndBranchDiffHonourAnExplicitBase(t *testing.T) {
	_, clone := remoteWithClone(t)
	gitIn(t, clone, "checkout", "-q", "-b", "release")
	writeFile(t, clone, "r.txt", "release only\n")
	gitIn(t, clone, "add", "r.txt")
	gitIn(t, clone, "commit", "-q", "-m", "release work")
	gitIn(t, clone, "push", "-q", "-u", "origin", "release")
	gitIn(t, clone, "checkout", "-q", "-b", "feature")
	writeFile(t, clone, "b.txt", "feature work\n")
	gitIn(t, clone, "add", "b.txt")
	gitIn(t, clone, "commit", "-q", "-m", "add b")

	v, err := Branch(context.Background(), clone, "release", 1<<20, false)
	if err != nil {
		t.Fatal(err)
	}
	if v.Base != "origin/release" || strings.Contains(v.Diff, "r.txt") || !strings.Contains(v.Diff, "b.txt") {
		t.Fatalf("view = %+v", v)
	}

	view, diff, err := BranchDiff(context.Background(), clone, "release")
	if err != nil {
		t.Fatal(err)
	}
	if view.Base != "origin/release" || len(diff.Files) != 1 || diff.Files[0].Path != "b.txt" || diff.Files[0].Additions != 1 {
		t.Fatalf("view = %+v diff = %+v", view, diff)
	}
	if _, _, err := BranchDiff(context.Background(), clone, "nope"); err == nil {
		t.Fatal("an unknown base should fail")
	}
}
