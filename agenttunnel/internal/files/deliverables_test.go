package files

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestListDeliverablesNewestFirstMarkdownOnly(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, DeliverablesDir, "t1")
	if err := os.MkdirAll(filepath.Join(dir, "nested.md"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeDeliverable(t, filepath.Join(dir, "turn-1.md"), "first", time.Unix(1000, 0))
	writeDeliverable(t, filepath.Join(dir, "turn-2.md"), "second", time.Unix(2000, 0))
	writeDeliverable(t, filepath.Join(dir, "notes.txt"), "not markdown", time.Unix(3000, 0))

	// A symlink to a file outside the thread's folder is never listed.
	outside := filepath.Join(t.TempDir(), "secret.md")
	writeDeliverable(t, outside, "outside", time.Unix(4000, 0))
	if err := os.Symlink(outside, filepath.Join(dir, "link.md")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}

	got, err := ListDeliverables(root, "t1")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 {
		t.Fatalf("got %d deliverables, want 2: %+v", len(got), got)
	}
	if got[0].Name != "turn-2.md" || got[1].Name != "turn-1.md" {
		t.Fatalf("order = %s, %s; want newest first", got[0].Name, got[1].Name)
	}
	if got[0].Path != ".deliverables/t1/turn-2.md" || got[0].ThreadID != "t1" || got[0].Size != int64(len("second")) {
		t.Fatalf("entry = %+v", got[0])
	}
}

func TestListDeliverablesMissingFolderIsEmpty(t *testing.T) {
	got, err := ListDeliverables(t.TempDir(), "t1")
	if err != nil || len(got) != 0 {
		t.Fatalf("got %+v, %v; want no deliverables and no error", got, err)
	}
}

func TestListDeliverablesRejectsUnsafeThreadIDs(t *testing.T) {
	root := t.TempDir()
	for _, id := range []string{"", ".", "..", "../t1", "a/b", `a\b`} {
		got, err := ListDeliverables(root, id)
		if err != nil || got != nil {
			t.Fatalf("threadID %q: got %+v, %v; want nothing", id, got, err)
		}
	}
	if got, err := ListDeliverables("", "t1"); err != nil || got != nil {
		t.Fatalf("empty root: got %+v, %v; want nothing", got, err)
	}
}

func writeDeliverable(t *testing.T, path, body string, mod time.Time) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(path, mod, mod); err != nil {
		t.Fatal(err)
	}
}

// HTML deliverables are listed beside markdown, and a sources/ folder inside a
// thread's deliverables is never listed.
func TestListDeliverablesIncludesHTMLAndSkipsSources(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, DeliverablesDir, "t1")
	writeDeliverable(t, filepath.Join(dir, "report.html"), "<p>hi</p>", time.Unix(2000, 0))
	writeDeliverable(t, filepath.Join(dir, "sources", "page.txt"), "fetched", time.Unix(3000, 0))
	writeDeliverable(t, filepath.Join(dir, "sources", "readme.md"), "fetched", time.Unix(3000, 0))

	got, err := ListDeliverables(root, "t1")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Name != "report.html" {
		t.Fatalf("listed %+v, want only report.html", got)
	}
}

// ReadDeliverable reads a file of the thread's own folder and nothing else.
func TestReadDeliverableStaysInsideTheThreadFolder(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, DeliverablesDir, "t1")
	writeDeliverable(t, filepath.Join(dir, "report.html"), "<p>hi</p>", time.Unix(2000, 0))
	writeDeliverable(t, filepath.Join(dir, "sources", "page.txt"), "fetched", time.Unix(3000, 0))
	writeDeliverable(t, filepath.Join(root, DeliverablesDir, "t2", "other.md"), "other", time.Unix(4000, 0))
	writeDeliverable(t, filepath.Join(root, "README.md"), "project", time.Unix(4000, 0))

	doc, err := ReadDeliverable(root, "t1", ".deliverables/t1/report.html")
	if err != nil || doc.Text != "<p>hi</p>" {
		t.Fatalf("ReadDeliverable html = %+v, %v", doc, err)
	}
	refused := []string{
		".deliverables/t1/../t2/other.md",
		".deliverables/t2/other.md",
		"README.md",
		"../README.md",
		".deliverables/t1/sources/page.txt",
		".deliverables/t1/sources/readme.md",
		"/etc/hosts",
		".deliverables/t1/notes.txt",
	}
	for _, rel := range refused {
		if _, err := ReadDeliverable(root, "t1", rel); err == nil {
			t.Errorf("ReadDeliverable(%q) was accepted", rel)
		}
	}
	if _, err := ReadDeliverable(root, "../t1", ".deliverables/t1/report.html"); err == nil {
		t.Fatal("an unsafe thread id was accepted")
	}
}

func TestWriteDeliverableWritesWithoutOverwriting(t *testing.T) {
	root := t.TempDir()
	rel, err := WriteDeliverable(root, "t1", "turn-1.md", "# Report")
	if err != nil || rel != ".deliverables/t1/turn-1.md" {
		t.Fatalf("write = %q, %v", rel, err)
	}
	if _, err := WriteDeliverable(root, "t1", "turn-1.md", "second"); !errors.Is(err, fs.ErrExist) {
		t.Fatalf("second write = %v; want fs.ErrExist", err)
	}
	body, err := os.ReadFile(filepath.Join(root, DeliverablesDir, "t1", "turn-1.md"))
	if err != nil || string(body) != "# Report" {
		t.Fatalf("body = %q, %v", body, err)
	}
	got, _ := ListDeliverables(root, "t1")
	if len(got) != 1 || got[0].Path != rel {
		t.Fatalf("listing = %+v", got)
	}
}

// The folder ignores itself in git, and the ignore file is never listed or
// replaced.
func TestWriteDeliverableKeepsTheFolderOutOfGit(t *testing.T) {
	root := t.TempDir()
	if _, err := WriteDeliverable(root, "t1", "turn-1.md", "x"); err != nil {
		t.Fatal(err)
	}
	ignore := filepath.Join(root, DeliverablesDir, ".gitignore")
	body, err := os.ReadFile(ignore)
	if err != nil || string(body) != "*\n" {
		t.Fatalf(".gitignore = %q, %v", body, err)
	}
	if got, _ := ListDeliverables(root, "t1"); len(got) != 1 || got[0].Name != "turn-1.md" {
		t.Fatalf("listing = %+v", got)
	}
	if err := os.WriteFile(ignore, []byte("mine\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := WriteDeliverable(root, "t2", "turn-1.md", "x"); err != nil {
		t.Fatal(err)
	}
	if body, _ := os.ReadFile(ignore); string(body) != "mine\n" {
		t.Fatalf("an existing .gitignore was replaced: %q", body)
	}
}

func TestWriteDeliverableRejectsBadIDsAndNames(t *testing.T) {
	root := t.TempDir()
	for _, id := range []string{"", ".", "..", "a/b", `a\b`} {
		if _, err := WriteDeliverable(root, id, "turn.md", "x"); err == nil {
			t.Fatalf("threadID %q: want an error", id)
		}
	}
	for _, name := range []string{"", "../x.md", "a/b.md", "notes.txt"} {
		if _, err := WriteDeliverable(root, "t1", name, "x"); err == nil {
			t.Fatalf("name %q: want an error", name)
		}
	}
	if _, err := os.Stat(filepath.Join(root, DeliverablesDir)); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("a refused write left a folder behind: %v", err)
	}
}
