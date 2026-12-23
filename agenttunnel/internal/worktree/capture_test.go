package worktree

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"
)

func TestParseNumstatReadsNULRecords(t *testing.T) {
	got := parseNumstat("3\t1\tmain.go\x00-\t-\tlogo.png\x00")
	want := []FileStat{{Path: "main.go", Added: 3, Removed: 1}, {Path: "logo.png"}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("parseNumstat = %+v, want %+v", got, want)
	}
}

// A folder that is not a git checkout has no snapshot, and that is not an error.
func TestCaptureOfANonGitFolderIsNil(t *testing.T) {
	snap, err := Capture(context.Background(), t.TempDir())
	if err != nil || snap != nil {
		t.Fatalf("Capture = %+v, %v; want nil and no error", snap, err)
	}
}

// Capture reads committed and uncommitted work beyond the base, and leaves the
// .deliverables folder out, since it holds copies of the work, not the work.
func TestCaptureReadsWorkBeyondTheBaseAndSkipsDeliverables(t *testing.T) {
	repo := initRepo(t)
	runGit(t, repo, "checkout", "-q", "-b", "feature")
	if err := os.WriteFile(filepath.Join(repo, "README.md"), []byte("changed\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(t, repo, "commit", "-q", "-am", "committed work")
	if err := os.WriteFile(filepath.Join(repo, "new.txt"), []byte("uncommitted\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(repo, ".deliverables", "t1"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, ".deliverables", "t1", "copy.md"), []byte("copy\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	mainHead := strings.TrimSpace(runGit(t, repo, "rev-parse", "main"))

	snap, err := Capture(context.Background(), repo)
	if err != nil || snap == nil {
		t.Fatalf("Capture = %+v, %v", snap, err)
	}
	if snap.Branch != "feature" || snap.Base != mainHead || snap.Head == "" {
		t.Fatalf("snapshot branch/base/head = %q/%q/%q", snap.Branch, snap.Base, snap.Head)
	}
	paths := map[string]FileStat{}
	for _, f := range snap.Files {
		paths[f.Path] = f
	}
	if _, ok := paths["README.md"]; !ok || paths["README.md"].Added != 1 {
		t.Fatalf("committed change missing or miscounted: %+v", snap.Files)
	}
	if _, ok := paths["new.txt"]; !ok {
		t.Fatalf("uncommitted file missing: %+v", snap.Files)
	}
	for p := range paths {
		if strings.HasPrefix(p, ".deliverables") {
			t.Fatalf("the deliverables folder counted as work: %s", p)
		}
	}
	if strings.Contains(string(snap.Patch), "copy.md") {
		t.Fatal("the patch includes the deliverables folder")
	}
}

// A stacked branch is measured against the branch it was cut from, the base gh
// recorded for it, not the default branch.
func TestCaptureMeasuresAStackedBranchFromItsRecordedBase(t *testing.T) {
	repo := initRepo(t)
	runGit(t, repo, "checkout", "-q", "-b", "parent")
	if err := os.WriteFile(filepath.Join(repo, "parent.txt"), []byte("p\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(t, repo, "add", "parent.txt")
	runGit(t, repo, "commit", "-q", "-m", "parent work")
	runGit(t, repo, "checkout", "-q", "-b", "child")
	if err := os.WriteFile(filepath.Join(repo, "child.txt"), []byte("c\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(t, repo, "add", "child.txt")
	runGit(t, repo, "commit", "-q", "-m", "child work")

	snap, err := Capture(context.Background(), repo)
	if err != nil || snap == nil {
		t.Fatalf("Capture without a record = %+v, %v", snap, err)
	}
	if len(snap.Files) != 2 {
		t.Fatalf("without a record the child is measured from main: %+v", snap.Files)
	}

	runGit(t, repo, "config", "branch.child."+mergeBaseKey, "parent")
	snap, err = Capture(context.Background(), repo)
	if err != nil || snap == nil {
		t.Fatalf("Capture with a record = %+v, %v", snap, err)
	}
	if len(snap.Files) != 1 || snap.Files[0].Path != "child.txt" {
		t.Fatalf("with gh-merge-base=parent the child's work is child.txt alone: %+v", snap.Files)
	}
	if want := strings.TrimSpace(runGit(t, repo, "rev-parse", "parent")); snap.Base != want {
		t.Fatalf("base = %s, want parent %s", snap.Base, want)
	}
}

// A patch larger than the cap is cut at the limit, while its SHA-256 still
// covers the whole diff and the flag says the text was cut.
func TestCaptureCapsThePatchAndHashesTheWholeDiff(t *testing.T) {
	repo := initRepo(t)
	runGit(t, repo, "checkout", "-q", "-b", "feature")
	if err := os.WriteFile(filepath.Join(repo, "big.txt"), []byte(strings.Repeat("line of text\n", 40000)), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(t, repo, "add", "big.txt")
	runGit(t, repo, "commit", "-q", "-m", "big file")
	expected := runGit(t, repo, "diff", "--binary", "--no-color", "--no-ext-diff", "main", "HEAD")
	if len(expected) <= maxPatchBytes {
		t.Fatalf("test patch is %d bytes, want more than the %d-byte cap", len(expected), maxPatchBytes)
	}
	sum := sha256.Sum256([]byte(expected))

	snap, err := Capture(context.Background(), repo)
	if err != nil || snap == nil {
		t.Fatalf("Capture = %+v, %v", snap, err)
	}
	if !snap.PatchTruncated || len(snap.Patch) != maxPatchBytes || string(snap.Patch) != expected[:maxPatchBytes] {
		t.Fatalf("patch = %d bytes truncated=%v, want the first %d bytes", len(snap.Patch), snap.PatchTruncated, maxPatchBytes)
	}
	if snap.PatchSHA256 != hex.EncodeToString(sum[:]) {
		t.Fatalf("PatchSHA256 = %s, want the hash of the whole diff %s", snap.PatchSHA256, hex.EncodeToString(sum[:]))
	}
}

func looseObjects(t *testing.T, repo string) int {
	t.Helper()
	for _, line := range strings.Split(runGit(t, repo, "count-objects", "-v"), "\n") {
		if rest, ok := strings.CutPrefix(line, "count: "); ok {
			n, err := strconv.Atoi(strings.TrimSpace(rest))
			if err == nil {
				return n
			}
		}
	}
	t.Fatal("git count-objects printed no count")
	return 0
}

// Capturing a build's changes writes its temporary blobs and trees into a
// throwaway object store, not the shared repository.
func TestCaptureLeavesNoLooseObjectsInTheSharedRepo(t *testing.T) {
	repo := initRepo(t)
	if err := os.WriteFile(filepath.Join(repo, "new.txt"), []byte("uncommitted\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	before := looseObjects(t, repo)
	snap, err := Capture(context.Background(), repo)
	if err != nil || snap == nil {
		t.Fatalf("Capture = %+v, %v", snap, err)
	}
	if after := looseObjects(t, repo); after != before {
		t.Fatalf("Capture added %d loose objects to the shared repo", after-before)
	}
}
