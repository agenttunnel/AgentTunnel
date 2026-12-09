package files

import (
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
