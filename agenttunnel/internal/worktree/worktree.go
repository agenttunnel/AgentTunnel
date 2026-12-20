// Package worktree manages the git worktrees that give a thread its own
// checkout of a project. A thread works on a fresh branch in a worktree; the
// project's own checkout is never switched or edited by an agent.
//
// Worktrees live in a sibling directory, <repo>.worktrees/, rather than inside
// the project tree: the project's git status, file tree and searches stay
// clean, and nothing lands in the daemon's StateDir.
//
// A worktree is a clean checkout of its branch. Files git ignores (node_modules,
// .env, build output) are absent from a new worktree, so project setup must run
// in it before agents need those files.
package worktree

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"

	"github.com/agenttunnel/agenttunnel-go/internal/contracts"
)

// Errors callers match on. Anything else from Create means "no worktree here";
// the caller falls back to the project path.
var (
	ErrNotRepoRoot = errors.New("project path is not a git repository root")
	ErrNoBase      = errors.New("repository has no default branch to start from")
	ErrDirty       = errors.New("worktree has uncommitted changes")
	ErrUnmanaged   = errors.New("path is not a worktree managed for this project")
)

// Info is one managed worktree with its live git facts.
type Info struct {
	Path   string
	Branch string
	Base   string
	// Exists is false when the directory is gone; such a worktree is prunable.
	Exists   bool
	Prunable bool
	Dirty    bool
	// Ahead and Behind count commits relative to Base.
	Ahead  int
	Behind int
}

// Dir is the directory that holds a project's worktrees.
func Dir(repo string) string {
	return filepath.Clean(repo) + ".worktrees"
}

// Resolve picks the directory agents run in. A thread that declares a worktree
// always resolves to it, even when the directory is gone: running in the project
// checkout instead would put agents in the user's own files. The fallback (the
// project path) applies only to a thread with no worktree at all. The turn-start
// gate restores a missing directory before any agent runs.
func Resolve(ref *contracts.WorktreeRef, fallback string) string {
	if ref != nil && ref.Path != "" {
		return ref.Path
	}
	return fallback
}

// Create cuts a fresh branch off the repository's default branch and checks it
// out in a new worktree for threadID. The branch and directory are named from
// text, usually the thread's title or its first prompt. The repo must be a
// repository root, and the default branch must already have a commit.
func Create(ctx context.Context, repo, text, threadID string) (contracts.WorktreeRef, error) {
	return CreateFrom(ctx, repo, text, threadID, "", "")
}

// CreateFrom is Create with the starting point named: the new branch begins at
// start (a commit or branch, e.g. a fetched pull request head) and base is the
// branch the work is meant to land on. An empty start or base means the
// repository's default branch.
func CreateFrom(ctx context.Context, repo, text, threadID, start, base string) (contracts.WorktreeRef, error) {
	if err := checkRepoRoot(ctx, repo); err != nil {
		return contracts.WorktreeRef{}, err
	}
	if start == "" || base == "" {
		name, ref, err := defaultBase(ctx, repo)
		if err != nil {
			return contracts.WorktreeRef{}, err
		}
		if start == "" {
			start = ref
		}
		if base == "" {
			base = name
		}
	}
	if err := os.MkdirAll(Dir(repo), 0o755); err != nil {
		return contracts.WorktreeRef{}, err
	}

	name := slug(text) + "-" + shortID(threadID)
	branch, path := name, filepath.Join(Dir(repo), name)
	for i := 2; exists(ctx, repo, branch) || pathExists(path); i++ {
		branch = fmt.Sprintf("%s-%d", name, i)
		path = filepath.Join(Dir(repo), branch)
	}

	if _, err := gitWorktree(ctx, repo, "add", "-b", branch, path, start); err != nil {
		// Drop the sibling directory we may have just made. Remove only succeeds
		// on an empty directory, so a populated one is left alone.
		_ = os.Remove(Dir(repo))
		return contracts.WorktreeRef{}, err
	}
	return contracts.WorktreeRef{Path: path, Branch: branch, Base: base}, nil
}

// CreateStacked cuts a worktree whose branch starts at parent's tip and lands
// on parent: a subthread's part of its parent's work. The branch records parent
// as its gh-merge-base, so `gh pr create` there targets the parent's branch.
func CreateStacked(ctx context.Context, repo, text, threadID, parent string) (contracts.WorktreeRef, error) {
	if !exists(ctx, repo, parent) {
		return contracts.WorktreeRef{}, fmt.Errorf("branch %q does not exist", parent)
	}
	ref, err := CreateFrom(ctx, repo, text, threadID, parent, parent)
	if err != nil {
		return ref, err
	}
	if _, err := git(ctx, repo, "config", "branch."+ref.Branch+"."+mergeBaseKey, parent); err != nil {
		_ = Remove(context.WithoutCancel(ctx), repo, ref.Path, true)
		return contracts.WorktreeRef{}, err
	}
	return ref, nil
}

// CreateFork cuts a worktree that starts where src stands now: a branch at its
// commit, landing where src lands, holding its uncommitted and untracked files
// as uncommitted changes. src is only read; its index and files are untouched.
func CreateFork(ctx context.Context, repo, text, threadID string, src contracts.WorktreeRef) (contracts.WorktreeRef, error) {
	head, err := git(ctx, src.Path, "rev-parse", "HEAD")
	if err != nil {
		return contracts.WorktreeRef{}, err
	}
	head = strings.TrimSpace(head)
	diff, err := workingDiff(ctx, src.Path, head)
	if err != nil {
		return contracts.WorktreeRef{}, err
	}
	ref, err := CreateFrom(ctx, repo, text, threadID, head, src.Base)
	if err != nil {
		return ref, err
	}
	undo := func(err error) (contracts.WorktreeRef, error) {
		_ = Remove(context.WithoutCancel(ctx), repo, ref.Path, true)
		return contracts.WorktreeRef{}, err
	}
	if src.Base != "" {
		if _, err := git(ctx, repo, "config", "branch."+ref.Branch+"."+mergeBaseKey, src.Base); err != nil {
			return undo(err)
		}
	}
	if len(diff) > 0 {
		if _, err := gitRun(ctx, ref.Path, nil, diff, "apply", "--binary", "--whitespace=nowarn"); err != nil {
			return undo(err)
		}
	}
	return ref, nil
}

// workingDiff is everything in dir that head does not hold, untracked files
// included, as a binary patch. The deliverables folder holds artifact copies,
// not work, so it is left out. It stages into a throwaway index and object
// store, never dir's.
func workingDiff(ctx context.Context, dir, head string) ([]byte, error) {
	snap, err := snapshotTree(ctx, dir, head, deliverablesFolder)
	if err != nil {
		return nil, err
	}
	defer snap.close()
	return gitRun(ctx, dir, snap.env, nil, "diff", "--binary", "--no-color", "--no-ext-diff", head, snap.tree)
}

// treeSnapshot is a temporary tree of dir's current contents. Its new blobs and
// trees live in a throwaway object store; the repository's objects are read
// through alternates, so the shared object database gains nothing.
type treeSnapshot struct {
	tree string
	tmp  string
	env  []string
}

func (s *treeSnapshot) close() { _ = os.RemoveAll(s.tmp) }

// snapshotTree writes the tree dir holds now (head plus every change, untracked
// files included) and returns it. Paths in exclude, given as pathspecs, are left
// out. It stages into a throwaway index and object store, never dir's index or
// the repository's object database.
func snapshotTree(ctx context.Context, dir, head string, exclude ...string) (*treeSnapshot, error) {
	out, err := git(ctx, dir, "rev-parse", "--git-path", "objects")
	if err != nil {
		return nil, err
	}
	objects := strings.TrimSpace(out)
	if !filepath.IsAbs(objects) {
		objects = filepath.Join(dir, objects)
	}
	if objects, err = filepath.Abs(objects); err != nil {
		return nil, err
	}
	tmp, err := os.MkdirTemp("", "agenttunnel-snapshot-")
	if err != nil {
		return nil, err
	}
	fail := func(err error) (*treeSnapshot, error) {
		_ = os.RemoveAll(tmp)
		return nil, err
	}
	objectDir := filepath.Join(tmp, "objects")
	if err := os.MkdirAll(objectDir, 0o755); err != nil {
		return fail(err)
	}
	env := []string{
		"GIT_INDEX_FILE=" + filepath.Join(tmp, "index"),
		"GIT_OBJECT_DIRECTORY=" + objectDir,
		"GIT_ALTERNATE_OBJECT_DIRECTORIES=" + objects,
	}
	add := []string{"add", "-A"}
	if len(exclude) > 0 {
		add = append(add, "--", ".")
		for _, p := range exclude {
			add = append(add, ":(exclude)"+p)
		}
	}
	for _, args := range [][]string{{"read-tree", head}, add} {
		if _, err := gitRun(ctx, dir, env, nil, args...); err != nil {
			return fail(err)
		}
	}
	tree, err := gitRun(ctx, dir, env, nil, "write-tree")
	if err != nil {
		return fail(err)
	}
	return &treeSnapshot{tree: strings.TrimSpace(string(tree)), tmp: tmp, env: env}, nil
}

// Snapshot is the work a checkout holds beyond its base: the branch and commit
// it is on, the commit it forked from, and the files and patch between the two,
// committed or not. Patch is capped to bound memory; PatchSHA256 still covers
// every byte git produced and PatchTruncated marks the cut.
type Snapshot struct {
	Branch         string
	Head           string
	Base           string
	Files          []FileStat
	Patch          []byte
	PatchSHA256    string
	PatchTruncated bool
}

// FileStat is one changed file and its line counts. A binary file counts zero.
type FileStat struct {
	Path    string
	Added   int
	Removed int
}

// deliverablesFolder holds a thread's readable copies of its artifacts. It is
// the work's byproduct, not the work, so a snapshot leaves it out.
const deliverablesFolder = ".deliverables"

// maxPatchBytes caps the patch kept in a Snapshot, matching the artifact
// ledger's cap. The full diff is still streamed into PatchSHA256.
const maxPatchBytes = 256 << 10

// Capture reads what dir holds beyond its base. The base is the commit the
// branch forked from: the one recorded for it by gh, else the default branch's.
// dir is not a git checkout gives nil and no error.
func Capture(ctx context.Context, dir string) (*Snapshot, error) {
	if _, err := git(ctx, dir, "rev-parse", "--is-inside-work-tree"); err != nil {
		return nil, nil
	}
	head, err := git(ctx, dir, "rev-parse", "--verify", "HEAD")
	if err != nil {
		return nil, err
	}
	head = strings.TrimSpace(head)
	branch, err := git(ctx, dir, "rev-parse", "--abbrev-ref", "HEAD")
	if err != nil {
		return nil, err
	}
	branch = strings.TrimSpace(branch)
	if branch == "HEAD" {
		branch = "" // detached
	}
	base, err := snapshotBase(ctx, dir, branch)
	if err != nil {
		return nil, err
	}
	tree, err := snapshotTree(ctx, dir, head, deliverablesFolder)
	if err != nil {
		return nil, err
	}
	defer tree.close()
	stat, err := gitRun(ctx, dir, tree.env, nil, "diff", "--numstat", "-z", "--no-renames", base, tree.tree)
	if err != nil {
		return nil, err
	}
	patch, sum, truncated, err := gitDiffCapped(ctx, dir, tree.env, base, tree.tree, maxPatchBytes)
	if err != nil {
		return nil, err
	}
	return &Snapshot{
		Branch: branch, Head: head, Base: base, Files: parseNumstat(string(stat)),
		Patch: patch, PatchSHA256: sum, PatchTruncated: truncated,
	}, nil
}

// gitDiffCapped streams git's binary diff into a bounded buffer and hashes the
// whole stream, so a large patch never has to fit in memory.
func gitDiffCapped(ctx context.Context, dir string, env []string, base, tree string, limit int) ([]byte, string, bool, error) {
	cmd := exec.CommandContext(ctx, "git", "-C", dir, "diff", "--binary", "--no-color", "--no-ext-diff", base, tree)
	if env != nil {
		cmd.Env = append(os.Environ(), env...)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, "", false, err
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		return nil, "", false, err
	}
	h := sha256.New()
	var buf bytes.Buffer
	truncated := false
	chunk := make([]byte, 32<<10)
	for {
		n, rerr := stdout.Read(chunk)
		if n > 0 {
			h.Write(chunk[:n])
			if !truncated {
				room := limit - buf.Len()
				if n <= room {
					buf.Write(chunk[:n])
				} else {
					if room > 0 {
						buf.Write(chunk[:room])
					}
					truncated = true
				}
			}
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
			return nil, "", false, rerr
		}
	}
	if err := cmd.Wait(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			return nil, "", false, err
		}
		return nil, "", false, fmt.Errorf("git diff: %s", msg)
	}
	sum := ""
	if buf.Len() > 0 || truncated {
		sum = hex.EncodeToString(h.Sum(nil))
	}
	return buf.Bytes(), sum, truncated, nil
}

// snapshotBase is the commit HEAD forked from. The branch's recorded gh-merge-base
// comes first, so a stacked branch is measured against its parent; the default
// branch is the fallback when that is missing or no longer exists.
func snapshotBase(ctx context.Context, dir, branch string) (string, error) {
	var refs []string
	if branch != "" {
		if out, err := git(ctx, dir, "config", "--get", "branch."+branch+"."+mergeBaseKey); err == nil {
			if ref := strings.TrimSpace(out); ref != "" {
				refs = append(refs, ref)
			}
		}
	}
	if _, ref, err := defaultBase(ctx, dir); err == nil {
		refs = append(refs, ref)
	}
	for _, ref := range refs {
		if out, err := git(ctx, dir, "merge-base", "HEAD", ref); err == nil {
			return strings.TrimSpace(out), nil
		}
	}
	// A repository whose default is neither main nor master (trunk, develop) has
	// no base to measure against. HEAD is one: the snapshot then holds the work
	// not yet committed, and the stage still completes.
	out, err := git(ctx, dir, "rev-parse", "--verify", "HEAD")
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(out), nil
}

// parseNumstat reads `git diff --numstat -z`: each record is "added\tremoved\tpath"
// and NUL-terminated, so a path with odd characters comes through as written.
func parseNumstat(out string) []FileStat {
	var files []FileStat
	for _, rec := range strings.Split(out, "\x00") {
		fields := strings.SplitN(rec, "\t", 3)
		if len(fields) != 3 {
			continue
		}
		added, _ := strconv.Atoi(fields[0]) // "-" for binary files
		removed, _ := strconv.Atoi(fields[1])
		files = append(files, FileStat{Path: fields[2], Added: added, Removed: removed})
	}
	return files
}

// mergeBaseKey is the per-branch git config gh reads as a pull request's base.
// A stacked branch's Base is read back from it.
const mergeBaseKey = "gh-merge-base"

// List reports every worktree of the project that lives in Dir(repo), with
// live git facts. Worktrees git knows about but that sit elsewhere are left
// alone: they are not ours to show or remove. A project that is not a
// repository root has none, so it lists as empty.
func List(ctx context.Context, repo string) ([]Info, error) {
	if err := checkRepoRoot(ctx, repo); err != nil {
		return nil, nil
	}
	out, err := gitWorktree(ctx, repo, "list", "--porcelain")
	if err != nil {
		return nil, err
	}
	base, _, _ := defaultBase(ctx, repo)
	stacked := mergeBases(ctx, repo)
	dir := canonical(Dir(repo))

	var infos []Info
	for _, rec := range parsePorcelain(out) {
		if !within(canonical(rec.path), dir) {
			continue
		}
		info := Info{Path: rec.path, Branch: rec.branch, Base: base, Prunable: rec.prunable}
		if b := stacked[rec.branch]; b != "" {
			info.Base = b
		}
		if fi, err := os.Stat(rec.path); err == nil && fi.IsDir() {
			info.Exists = true
		} else {
			info.Prunable = true
		}
		infos = append(infos, info)
	}

	// Each live worktree costs two git processes. They run through a small pool;
	// every worker writes only its own slot, so the output keeps git's order.
	sem := make(chan struct{}, listWorkers)
	var wg sync.WaitGroup
	for i := range infos {
		if !infos[i].Exists {
			continue
		}
		wg.Add(1)
		sem <- struct{}{}
		go func(info *Info) {
			defer func() { <-sem; wg.Done() }()
			fillFacts(ctx, info)
		}(&infos[i])
	}
	wg.Wait()
	return infos, nil
}

// mergeBases maps each branch with a recorded gh-merge-base to it, in one git
// process. A repository with none maps nothing.
func mergeBases(ctx context.Context, repo string) map[string]string {
	out, err := git(ctx, repo, "config", "--get-regexp", `^branch\..*\.`+mergeBaseKey+`$`)
	if err != nil {
		return nil
	}
	bases := map[string]string{}
	for _, line := range strings.Split(out, "\n") {
		key, val, ok := strings.Cut(line, " ")
		if !ok {
			continue
		}
		branch := strings.TrimSuffix(strings.TrimPrefix(key, "branch."), "."+mergeBaseKey)
		bases[branch] = strings.TrimSpace(val)
	}
	return bases
}

// listWorkers bounds the git processes List runs at once, so a project with many
// worktrees does not fork a flood of git children.
const listWorkers = 4

// fillFacts sets the live git facts of one existing worktree.
func fillFacts(ctx context.Context, info *Info) {
	status, _ := git(ctx, info.Path, "status", "--porcelain")
	info.Dirty = strings.TrimSpace(status) != ""
	if info.Base != "" && info.Branch != "" {
		counts, err := git(ctx, info.Path, "rev-list", "--left-right", "--count", info.Base+"..."+info.Branch)
		if err == nil {
			info.Behind, info.Ahead = parseCounts(counts)
		}
	}
}

// Remove deletes a managed worktree. A dirty worktree is refused unless force is
// set. The branch is deleted only when git considers it merged, so unmerged
// work is never lost with the directory.
func Remove(ctx context.Context, repo, path string, force bool) error {
	infos, err := List(ctx, repo)
	if err != nil {
		return err
	}
	var target *Info
	for i := range infos {
		if canonical(infos[i].Path) == canonical(path) {
			target = &infos[i]
			break
		}
	}
	if target == nil {
		return ErrUnmanaged
	}
	if !target.Exists {
		if _, err := gitWorktree(ctx, repo, "prune"); err != nil {
			return err
		}
	} else {
		if target.Dirty && !force {
			return ErrDirty
		}
		args := []string{"remove"}
		if force {
			args = append(args, "--force")
		}
		if _, err := gitWorktree(ctx, repo, append(args, target.Path)...); err != nil {
			return err
		}
	}
	if target.Branch != "" {
		// Best effort: git refuses to delete an unmerged branch, which is the
		// point. The branch stays so the work is still reachable.
		_, _ = git(ctx, repo, "branch", "-d", target.Branch)
	}
	return nil
}

// Discard removes a worktree cut moments ago, and its branch. Nothing was
// committed to either, so unlike Remove it never leaves the branch behind. It
// is for cleaning up after a multi-checkout create that failed part way.
func Discard(ctx context.Context, repo string, ref contracts.WorktreeRef) {
	_ = Remove(context.WithoutCancel(ctx), repo, ref.Path, true)
	_, _ = git(context.WithoutCancel(ctx), repo, "branch", "-D", ref.Branch)
}

// Restore cuts ref's worktree again, at ref's path, from its branch, after the
// directory was lost. The branch keeps its commits, so nothing is lost; a branch
// that is gone cannot be restored.
func Restore(ctx context.Context, repo string, ref contracts.WorktreeRef) error {
	if !exists(ctx, repo, ref.Branch) {
		return fmt.Errorf("branch %q no longer exists", ref.Branch)
	}
	if err := Prune(ctx, repo); err != nil {
		return err
	}
	_, err := git(ctx, repo, "worktree", "add", ref.Path, ref.Branch)
	return err
}

// Prune drops administrative records of worktrees whose directories are gone.
func Prune(ctx context.Context, repo string) error {
	_, err := gitWorktree(ctx, repo, "prune")
	return err
}

// checkRepoRoot requires repo to be the top of a git repository: a subdirectory
// would put the agent in a different place than the project path names.
func checkRepoRoot(ctx context.Context, repo string) error {
	// A repository root always has a .git entry. Checking it first means a project
	// that is not a repo costs a stat, not a git process, so callers may retry on
	// every turn and pick up a project that was git init'ed since.
	if _, err := os.Stat(filepath.Join(repo, ".git")); err != nil {
		return ErrNotRepoRoot
	}
	top, err := git(ctx, repo, "rev-parse", "--show-toplevel")
	if err != nil {
		return ErrNotRepoRoot
	}
	if canonical(strings.TrimSpace(top)) != canonical(repo) {
		return ErrNotRepoRoot
	}
	return nil
}

// defaultBase returns the default branch's name and the ref to cut from. It
// prefers origin's HEAD, then local main or master.
func defaultBase(ctx context.Context, repo string) (name, ref string, err error) {
	if out, err := git(ctx, repo, "symbolic-ref", "--quiet", "--short", "refs/remotes/origin/HEAD"); err == nil {
		if n := strings.TrimPrefix(strings.TrimSpace(out), "origin/"); n != "" {
			if exists(ctx, repo, n) {
				return n, n, nil
			}
			if remoteExists(ctx, repo, n) {
				return n, "origin/" + n, nil
			}
		}
	}
	for _, n := range []string{"main", "master"} {
		if exists(ctx, repo, n) {
			return n, n, nil
		}
	}
	return "", "", ErrNoBase
}

// exists reports whether a local branch named branch has a commit.
func exists(ctx context.Context, repo, branch string) bool {
	_, err := git(ctx, repo, "rev-parse", "--verify", "--quiet", "refs/heads/"+branch)
	return err == nil
}

func remoteExists(ctx context.Context, repo, branch string) bool {
	_, err := git(ctx, repo, "rev-parse", "--verify", "--quiet", "refs/remotes/origin/"+branch)
	return err == nil
}

// git runs one git command in dir and returns its stdout. Errors carry stderr.
// worktreeMu serializes git's worktree commands in this process. Git reads every
// worktree of a repository on each add, so two adds at once can fail on each
// other's half-written entry; the build that loses would then run in the project
// checkout.
var worktreeMu sync.Mutex

// gitWorktree runs a `git worktree` command under worktreeMu.
func gitWorktree(ctx context.Context, repo string, args ...string) (string, error) {
	worktreeMu.Lock()
	defer worktreeMu.Unlock()
	return git(ctx, repo, append([]string{"worktree"}, args...)...)
}

func git(ctx context.Context, dir string, args ...string) (string, error) {
	out, err := gitRun(ctx, dir, nil, nil, args...)
	return string(out), err
}

// gitRun is git with extra environment and stdin.
func gitRun(ctx context.Context, dir string, env []string, stdin []byte, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, "git", append([]string{"-C", dir}, args...)...)
	if env != nil {
		cmd.Env = append(os.Environ(), env...)
	}
	if stdin != nil {
		cmd.Stdin = bytes.NewReader(stdin)
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			return nil, err
		}
		return nil, fmt.Errorf("git %s: %s", args[0], msg)
	}
	return stdout.Bytes(), nil
}

type porcelainRecord struct {
	path     string
	branch   string
	prunable bool
}

// parsePorcelain reads `git worktree list --porcelain`: blank-line separated
// records, each starting with a "worktree <path>" line.
func parsePorcelain(out string) []porcelainRecord {
	var recs []porcelainRecord
	var cur *porcelainRecord
	for _, line := range strings.Split(out, "\n") {
		switch {
		case strings.HasPrefix(line, "worktree "):
			recs = append(recs, porcelainRecord{path: strings.TrimPrefix(line, "worktree ")})
			cur = &recs[len(recs)-1]
		case cur == nil:
		case strings.HasPrefix(line, "branch refs/heads/"):
			cur.branch = strings.TrimPrefix(line, "branch refs/heads/")
		case strings.HasPrefix(line, "prunable"):
			cur.prunable = true
		}
	}
	return recs
}

// parseCounts reads `git rev-list --left-right --count base...branch`, which
// prints "<commits only in base>\t<commits only in branch>".
func parseCounts(out string) (behind, ahead int) {
	fields := strings.Fields(out)
	if len(fields) != 2 {
		return 0, 0
	}
	behind, _ = strconv.Atoi(fields[0])
	ahead, _ = strconv.Atoi(fields[1])
	return behind, ahead
}

// canonical resolves symlinks so /var and /private/var compare equal. A path
// that does not exist yet is compared as given.
func canonical(p string) string {
	abs, err := filepath.Abs(p)
	if err != nil {
		abs = p
	}
	if real, err := filepath.EvalSymlinks(abs); err == nil {
		return real
	}
	// The directory may not exist yet; resolve its parent so the prefix still
	// matches what git prints.
	parent, base := filepath.Split(abs)
	if real, err := filepath.EvalSymlinks(filepath.Clean(parent)); err == nil {
		return filepath.Join(real, base)
	}
	return abs
}

// SamePath reports whether two paths name the same directory, through symlinks.
func SamePath(a, b string) bool {
	return canonical(a) == canonical(b)
}

func within(p, dir string) bool {
	rel, err := filepath.Rel(dir, p)
	return err == nil && rel != "." && !strings.HasPrefix(rel, "..")
}

func pathExists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}

// slugMax bounds the words-and-dashes fragment of a branch name.
const slugMax = 40

// slug turns a thread's title or first prompt into a branch-safe fragment. A
// cut at slugMax keeps only whole words, so the name never ends mid-word. The
// app's own name is left out: a branch says what the work is, not what made it.
func slug(text string) string {
	var b strings.Builder
	dash := true
	truncated := false
	for _, r := range strings.ReplaceAll(strings.ToLower(text), "agenttunnel", "") {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
			dash = false
		} else if !dash {
			b.WriteByte('-')
			dash = true
		}
		if b.Len() >= slugMax {
			truncated = true
			break
		}
	}
	s := strings.Trim(b.String(), "-")
	if truncated {
		if i := strings.LastIndexByte(s, '-'); i > 0 {
			s = s[:i]
		}
	}
	if s == "" {
		return "thread"
	}
	return s
}

// shortID keeps the random part of a thread id (th_<hex>) for the branch name.
func shortID(id string) string {
	id = strings.TrimPrefix(id, "th_")
	if len(id) > 8 {
		id = id[:8]
	}
	return id
}
