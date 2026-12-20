package worktree

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/agenttunnel/agenttunnel-go/internal/contracts"
)

// initRepo makes a real repository with one commit on main, the shape a
// project checkout has.
func initRepo(t *testing.T) string {
	t.Helper()
	repo := filepath.Join(t.TempDir(), "proj")
	if err := os.MkdirAll(repo, 0o755); err != nil {
		t.Fatal(err)
	}
	runGit(t, repo, "init", "-q", "-b", "main")
	if err := os.WriteFile(filepath.Join(repo, "README.md"), []byte("hi\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(t, repo, "add", "README.md")
	runGit(t, repo, "commit", "-q", "-m", "init")
	return repo
}

func runGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	cmd.Env = append(os.Environ(),
		"GIT_AUTHOR_NAME=test", "GIT_AUTHOR_EMAIL=test@example.com",
		"GIT_COMMITTER_NAME=test", "GIT_COMMITTER_EMAIL=test@example.com",
	)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return string(out)
}

func TestCreateCutsFreshBranchOutsideRepo(t *testing.T) {
	repo := initRepo(t)
	ref, err := Create(context.Background(), repo, "Fix the login bug!", "th_0123456789abcdef")
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if ref.Base != "main" {
		t.Fatalf("base = %q, want main", ref.Base)
	}
	if ref.Branch != "fix-the-login-bug-01234567" {
		t.Fatalf("branch = %q", ref.Branch)
	}
	if ref.Branch == ref.Base {
		t.Fatal("worktree reused the base branch")
	}
	if want := Dir(repo); filepath.Dir(ref.Path) != want {
		t.Fatalf("worktree %q is not inside %q", ref.Path, want)
	}
	if !strings.HasPrefix(ref.Path, repo+".worktrees") {
		t.Fatalf("worktree %q is not a sibling of the repo", ref.Path)
	}
	if got := strings.TrimSpace(runGit(t, ref.Path, "rev-parse", "--abbrev-ref", "HEAD")); got != ref.Branch {
		t.Fatalf("worktree HEAD = %q, want %q", got, ref.Branch)
	}
	// The project checkout keeps its own branch and sees no nested checkout.
	if got := strings.TrimSpace(runGit(t, repo, "rev-parse", "--abbrev-ref", "HEAD")); got != "main" {
		t.Fatalf("project HEAD moved to %q", got)
	}
	if status := strings.TrimSpace(runGit(t, repo, "status", "--porcelain")); status != "" {
		t.Fatalf("project status is dirty: %q", status)
	}
}

func TestCreateFallsBackOnNonRepo(t *testing.T) {
	dir := t.TempDir()
	if _, err := Create(context.Background(), dir, "x", "th_aa"); !errors.Is(err, ErrNotRepoRoot) {
		t.Fatalf("err = %v, want ErrNotRepoRoot", err)
	}
}

func TestCreateRefusesSubdirectoryOfRepo(t *testing.T) {
	repo := initRepo(t)
	sub := filepath.Join(repo, "pkg")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := Create(context.Background(), sub, "x", "th_aa"); !errors.Is(err, ErrNotRepoRoot) {
		t.Fatalf("err = %v, want ErrNotRepoRoot", err)
	}
}

func TestCreateFallsBackOnEmptyRepo(t *testing.T) {
	repo := filepath.Join(t.TempDir(), "empty")
	if err := os.MkdirAll(repo, 0o755); err != nil {
		t.Fatal(err)
	}
	runGit(t, repo, "init", "-q", "-b", "main")
	if _, err := Create(context.Background(), repo, "x", "th_aa"); !errors.Is(err, ErrNoBase) {
		t.Fatalf("err = %v, want ErrNoBase", err)
	}
}

func TestCreateFallsBackWhenParentReadOnly(t *testing.T) {
	repo := initRepo(t)
	parent := filepath.Dir(repo)
	if err := os.Chmod(parent, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(parent, 0o755) })
	if _, err := Create(context.Background(), repo, "x", "th_aa"); err == nil {
		t.Fatal("Create succeeded in a read-only parent")
	}
}

func TestListReportsLiveFacts(t *testing.T) {
	repo := initRepo(t)
	ctx := context.Background()
	ref, err := Create(ctx, repo, "feature", "th_11111111")
	if err != nil {
		t.Fatal(err)
	}
	// One commit ahead of main, then a dirty file.
	if err := os.WriteFile(filepath.Join(ref.Path, "a.txt"), []byte("a"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(t, ref.Path, "add", "a.txt")
	runGit(t, ref.Path, "commit", "-q", "-m", "work")
	if err := os.WriteFile(filepath.Join(ref.Path, "dirty.txt"), []byte("d"), 0o644); err != nil {
		t.Fatal(err)
	}

	infos, err := List(ctx, repo)
	if err != nil {
		t.Fatal(err)
	}
	if len(infos) != 1 {
		t.Fatalf("got %d worktrees, want 1", len(infos))
	}
	got := infos[0]
	if got.Branch != ref.Branch || !got.Exists || got.Prunable {
		t.Fatalf("info = %+v", got)
	}
	if !got.Dirty || got.Ahead != 1 || got.Behind != 0 {
		t.Fatalf("dirty/ahead/behind = %v/%d/%d, want true/1/0", got.Dirty, got.Ahead, got.Behind)
	}
}

func TestListMarksMissingDirectoryPrunable(t *testing.T) {
	repo := initRepo(t)
	ctx := context.Background()
	ref, err := Create(ctx, repo, "gone", "th_22222222")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(ref.Path); err != nil {
		t.Fatal(err)
	}
	infos, err := List(ctx, repo)
	if err != nil {
		t.Fatal(err)
	}
	if len(infos) != 1 || infos[0].Exists || !infos[0].Prunable {
		t.Fatalf("infos = %+v, want one missing prunable worktree", infos)
	}
}

func TestRemoveRefusesDirtyUnlessForced(t *testing.T) {
	repo := initRepo(t)
	ctx := context.Background()
	ref, err := Create(ctx, repo, "dirty", "th_33333333")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(ref.Path, "scratch.txt"), []byte("s"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := Remove(ctx, repo, ref.Path, false); !errors.Is(err, ErrDirty) {
		t.Fatalf("err = %v, want ErrDirty", err)
	}
	if _, err := os.Stat(ref.Path); err != nil {
		t.Fatal("refused remove still deleted the worktree")
	}
	if err := Remove(ctx, repo, ref.Path, true); err != nil {
		t.Fatalf("forced Remove: %v", err)
	}
	if _, err := os.Stat(ref.Path); !os.IsNotExist(err) {
		t.Fatal("forced remove left the directory behind")
	}
}

func TestRemoveDeletesMergedBranchOnly(t *testing.T) {
	repo := initRepo(t)
	ctx := context.Background()
	ref, err := Create(ctx, repo, "clean", "th_44444444")
	if err != nil {
		t.Fatal(err)
	}
	if err := Remove(ctx, repo, ref.Path, false); err != nil {
		t.Fatalf("Remove: %v", err)
	}
	// A fresh branch with no commits is merged, so git deletes it.
	if exists(ctx, repo, ref.Branch) {
		t.Fatal("merged branch survived removal")
	}
}

func TestRemoveRejectsPathOutsideManagedDir(t *testing.T) {
	repo := initRepo(t)
	if err := Remove(context.Background(), repo, repo, true); !errors.Is(err, ErrUnmanaged) {
		t.Fatalf("err = %v, want ErrUnmanaged", err)
	}
}

func TestPruneDropsMissingWorktree(t *testing.T) {
	repo := initRepo(t)
	ctx := context.Background()
	ref, err := Create(ctx, repo, "stale", "th_55555555")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(ref.Path); err != nil {
		t.Fatal(err)
	}
	if err := Prune(ctx, repo); err != nil {
		t.Fatalf("Prune: %v", err)
	}
	infos, err := List(ctx, repo)
	if err != nil {
		t.Fatal(err)
	}
	if len(infos) != 0 {
		t.Fatalf("prune left %d managed worktrees", len(infos))
	}
}

func TestResolvePrefersExistingWorktree(t *testing.T) {
	wt := t.TempDir()
	fallback := "/project"

	if got := Resolve(&contracts.WorktreeRef{Path: wt}, fallback); got != wt {
		t.Fatalf("Resolve = %q, want worktree", got)
	}
	if got := Resolve(nil, fallback); got != fallback {
		t.Fatalf("Resolve(nil) = %q, want fallback", got)
	}
	missing := &contracts.WorktreeRef{Path: filepath.Join(wt, "gone")}
	// A declared worktree never degrades to the fallback, even when its
	// directory is gone: the turn-start gate restores it.
	if got := Resolve(missing, fallback); got != missing.Path {
		t.Fatalf("Resolve(missing) = %q, want the declared path %q", got, missing.Path)
	}
}

// Resolve never hands back the project path while a thread declares a worktree,
// whether or not that worktree's directory still exists.
func TestResolveNeverFallsBackWhileRefIsSet(t *testing.T) {
	project := t.TempDir()
	refs := []*contracts.WorktreeRef{
		{Path: filepath.Join(project+".worktrees", "live")},
		{Path: filepath.Join(project+".worktrees", "gone"), Inherited: true},
	}
	for _, ref := range refs {
		if got := Resolve(ref, project); got == project || got != ref.Path {
			t.Fatalf("Resolve(%+v) = %q, want the declared path", ref, got)
		}
	}
}

// List fills live facts through a bounded pool. With more worktrees than pool
// slots, each row must still carry its own facts, in the order git lists them.
func TestListKeepsGitOrderWithMoreWorktreesThanWorkers(t *testing.T) {
	repo := initRepo(t)
	ctx := context.Background()
	const n = listWorkers*2 + 1
	for i := 0; i < n; i++ {
		// The thread id's last letter names the branch, so row i is i commits ahead.
		ref, err := Create(ctx, repo, "feature", "th_0000000"+string(rune('a'+i)))
		if err != nil {
			t.Fatal(err)
		}
		for c := 0; c < i; c++ {
			name := filepath.Join(ref.Path, "f"+string(rune('a'+c))+".txt")
			if err := os.WriteFile(name, []byte("x"), 0o644); err != nil {
				t.Fatal(err)
			}
			runGit(t, ref.Path, "add", ".")
			runGit(t, ref.Path, "commit", "-q", "-m", "c")
		}
	}

	infos, err := List(ctx, repo)
	if err != nil {
		t.Fatal(err)
	}
	if len(infos) != n {
		t.Fatalf("got %d worktrees, want %d", len(infos), n)
	}
	var want []string
	for _, rec := range parsePorcelain(runGit(t, repo, "worktree", "list", "--porcelain")) {
		if within(canonical(rec.path), canonical(Dir(repo))) {
			want = append(want, rec.path)
		}
	}
	for i, info := range infos {
		if !SamePath(info.Path, want[i]) {
			t.Fatalf("row %d = %q, want git's order %q", i, info.Path, want[i])
		}
		if wantAhead := int(info.Branch[len(info.Branch)-1] - 'a'); info.Ahead != wantAhead || !info.Exists {
			t.Fatalf("row %d (%s) ahead = %d, want %d", i, info.Branch, info.Ahead, wantAhead)
		}
	}
}

func TestSlugNamesFromWholeWords(t *testing.T) {
	long := "Fix the peer mailbox so lead messages are never dropped when a subagent restarts"
	cases := map[string]string{
		"Fix the login bug!":           "fix-the-login-bug",
		"  ":                           "thread",
		"AgentTunnel":                  "thread",
		"Speed up AgentTunnel startup": "speed-up-startup",
		"数据":                           "thread",
		long:                           "fix-the-peer-mailbox-so-lead-messages",
		"supercalifragilisticexpialidocious-and-then-some-more-words-here": "supercalifragilisticexpialidocious-and",
	}
	for in, want := range cases {
		if got := slug(in); got != want {
			t.Errorf("slug(%q) = %q, want %q", in, got, want)
		}
	}
}

// A worktree can start from any commit, not just the default branch: a review
// of a pull request begins at its head and keeps the branch it targets as base.
func TestCreateFromStartsAtTheGivenCommit(t *testing.T) {
	repo := initRepo(t)
	runGit(t, repo, "checkout", "-q", "-b", "pr-head")
	if err := os.WriteFile(filepath.Join(repo, "pr.txt"), []byte("pr\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(t, repo, "add", "pr.txt")
	runGit(t, repo, "commit", "-q", "-m", "pr work")
	head := strings.TrimSpace(runGit(t, repo, "rev-parse", "HEAD"))
	runGit(t, repo, "checkout", "-q", "main")

	ref, err := CreateFrom(context.Background(), repo, "Review 7", "th_0123456789abcdef", head, "release")
	if err != nil {
		t.Fatalf("CreateFrom: %v", err)
	}
	if ref.Base != "release" {
		t.Fatalf("base = %q, want release", ref.Base)
	}
	if _, err := os.Stat(filepath.Join(ref.Path, "pr.txt")); err != nil {
		t.Fatalf("the worktree should hold the start commit's files: %v", err)
	}
	if got := strings.TrimSpace(runGit(t, ref.Path, "rev-parse", "HEAD")); got != head {
		t.Fatalf("worktree HEAD = %s, want %s", got, head)
	}
}

// A stacked worktree starts at the parent's committed tip and lands on the
// parent's branch: gh reads that target from the branch config, and List
// reports it as the base its ahead count is measured from.
func TestCreateStackedLandsOnTheParentBranch(t *testing.T) {
	ctx := context.Background()
	repo := initRepo(t)
	parent, err := Create(ctx, repo, "parent", "th_parent0")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(parent.Path, "parent.txt"), []byte("p\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(t, parent.Path, "add", "parent.txt")
	runGit(t, parent.Path, "commit", "-q", "-m", "parent work")

	child, err := CreateStacked(ctx, repo, "child", "th_child00", parent.Branch)
	if err != nil {
		t.Fatalf("CreateStacked: %v", err)
	}
	if child.Base != parent.Branch || child.Path == parent.Path || child.Branch == parent.Branch {
		t.Fatalf("child = %+v, want its own branch based on %q", child, parent.Branch)
	}
	if _, err := os.Stat(filepath.Join(child.Path, "parent.txt")); err != nil {
		t.Fatalf("child worktree misses the parent's commit: %v", err)
	}
	if got := strings.TrimSpace(runGit(t, repo, "config", "branch."+child.Branch+".gh-merge-base")); got != parent.Branch {
		t.Fatalf("gh-merge-base = %q, want %q", got, parent.Branch)
	}

	if err := os.WriteFile(filepath.Join(child.Path, "child.txt"), []byte("c\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(t, child.Path, "add", "child.txt")
	runGit(t, child.Path, "commit", "-q", "-m", "child work")
	infos, err := List(ctx, repo)
	if err != nil {
		t.Fatal(err)
	}
	bases := map[string]Info{}
	for _, info := range infos {
		bases[info.Branch] = info
	}
	if got := bases[child.Branch]; got.Base != parent.Branch || got.Ahead != 1 {
		t.Fatalf("child listed as %+v, want base %q and 1 ahead", got, parent.Branch)
	}
	if got := bases[parent.Branch]; got.Base != "main" || got.Ahead != 1 {
		t.Fatalf("parent listed as %+v, want base main and 1 ahead", got)
	}

	if _, err := CreateStacked(ctx, repo, "orphan", "th_orphan0", "agenttunnel/gone"); err == nil {
		t.Fatal("CreateStacked cut from a branch that does not exist")
	}
}

func TestCreateForkCarriesUncommittedWorkAndLeavesSourceAlone(t *testing.T) {
	ctx := context.Background()
	repo := initRepo(t)
	src, err := Create(ctx, repo, "source", "th_source0")
	if err != nil {
		t.Fatal(err)
	}
	write := func(dir, name, body string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write(src.Path, "committed.txt", "c\n")
	runGit(t, src.Path, "add", "committed.txt")
	runGit(t, src.Path, "commit", "-q", "-m", "work")
	write(src.Path, "README.md", "edited\n")
	write(src.Path, "staged.txt", "s\n")
	runGit(t, src.Path, "add", "staged.txt")
	write(src.Path, "untracked.txt", "u\n")
	if err := os.Remove(filepath.Join(src.Path, "committed.txt")); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(src.Path, ".deliverables", "th_source0"), 0o755); err != nil {
		t.Fatal(err)
	}
	write(src.Path, filepath.Join(".deliverables", "th_source0", "copy.md"), "copy\n")
	before := runGit(t, src.Path, "status", "--porcelain")

	fork, err := CreateFork(ctx, repo, "fork", "th_fork0000", src)
	if err != nil {
		t.Fatalf("CreateFork: %v", err)
	}
	if fork.Path == src.Path || fork.Branch == src.Branch || fork.Base != src.Base {
		t.Fatalf("fork = %+v, want its own branch landing on %q", fork, src.Base)
	}
	if got, want := runGit(t, fork.Path, "rev-parse", "HEAD"), runGit(t, src.Path, "rev-parse", "HEAD"); got != want {
		t.Fatalf("fork HEAD = %s, want source HEAD %s", got, want)
	}
	for name, want := range map[string]string{"README.md": "edited\n", "staged.txt": "s\n", "untracked.txt": "u\n"} {
		got, err := os.ReadFile(filepath.Join(fork.Path, name))
		if err != nil || string(got) != want {
			t.Fatalf("fork %s = %q, %v; want %q", name, got, err, want)
		}
	}
	if _, err := os.Stat(filepath.Join(fork.Path, "committed.txt")); !os.IsNotExist(err) {
		t.Fatalf("a file deleted in the source is still in the fork: %v", err)
	}
	if _, err := os.Stat(filepath.Join(fork.Path, ".deliverables")); !os.IsNotExist(err) {
		t.Fatalf("the fork copied the deliverables folder: %v", err)
	}
	if after := runGit(t, src.Path, "status", "--porcelain"); after != before {
		t.Fatalf("source status changed:\n%s\nwant\n%s", after, before)
	}
}
