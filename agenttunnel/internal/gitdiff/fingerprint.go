package gitdiff

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// CheckoutFingerprint changes whenever a review's checkout does: a commit, a
// moved base, a file the branch changes being edited, or a new untracked file.
// It is cheap enough to take every few seconds: one rev-parse per ref, one
// status, and a stat per changed file. A missing base hashes as empty, so the
// fingerprint still moves when the rest of the checkout does.
func CheckoutFingerprint(ctx context.Context, workdir, base string) (string, error) {
	head, err := run(ctx, workdir, "rev-parse", "HEAD")
	if err != nil {
		return "", err
	}
	// A base that does not resolve yet is not an error here: review.branch
	// reports it when the diff is read.
	baseSHA, _ := run(ctx, workdir, "rev-parse", "--verify", "--quiet", base)
	status, err := run(ctx, workdir, "status", "--porcelain=v1", "-z", "--untracked-files=all")
	if err != nil {
		return "", err
	}

	h := sha256.New()
	fmt.Fprintf(h, "%s\x00%s\x00", strings.TrimSpace(head), strings.TrimSpace(baseSHA))
	for _, entry := range strings.Split(status, "\x00") {
		// Each entry is "XY path"; a rename's old path has no status and is
		// hashed as a plain path, which only adds a stat.
		if len(entry) < 4 {
			continue
		}
		fmt.Fprintf(h, "%s\x00", entry)
		if fi, err := os.Stat(filepath.Join(workdir, entry[3:])); err == nil {
			fmt.Fprintf(h, "%d:%d\x00", fi.Size(), fi.ModTime().UnixNano())
		}
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}
