package gitdiff

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

// The fingerprint moves for each kind of change a review must show: an edit
// that keeps the file's size, a new commit, and an untracked file. It holds
// still when nothing changed.
func TestCheckoutFingerprintMovesWithTheCheckout(t *testing.T) {
	_, clone := remoteWithClone(t)
	ctx := context.Background()
	fp := func() string {
		t.Helper()
		s, err := CheckoutFingerprint(ctx, clone, "main")
		if err != nil {
			t.Fatal(err)
		}
		return s
	}

	writeFile(t, clone, "a.txt", "two\n")
	edited := fp()
	if fp() != edited {
		t.Fatal("an unchanged checkout must fingerprint the same")
	}

	writeFile(t, clone, "a.txt", "tw0\n") // same size, new content
	if edited == fp() {
		t.Fatal("an edit that keeps the size did not move the fingerprint")
	}
	gitIn(t, clone, "add", "a.txt")
	gitIn(t, clone, "commit", "-q", "-m", "edit")
	committed := fp()

	writeFile(t, clone, "new.txt", "hi\n")
	untracked := fp()
	if untracked == committed {
		t.Fatal("a new untracked file did not move the fingerprint")
	}
	if err := os.Remove(filepath.Join(clone, "new.txt")); err != nil {
		t.Fatal(err)
	}
	if fp() != committed {
		t.Fatal("removing the untracked file should restore the fingerprint")
	}
}
