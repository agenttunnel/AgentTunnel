package files

import (
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"
)

// MaxMarkdownBytes caps a markdown document the viewer loads. Larger files are
// refused rather than truncated, so the viewer never shows a silently cut page.
const MaxMarkdownBytes = MaxReadBytes

// MarkdownFile is one markdown document for the read-only viewer.
type MarkdownFile struct {
	Path string `json:"path"`
	Size int64  `json:"size"`
	Text string `json:"text"`
}

// ReadMarkdown returns a markdown document under root. rel is root-relative or
// an absolute path. The resolved file (after symlinks) must sit inside root and
// end in .md or .markdown, and must be at most MaxMarkdownBytes. Anything else
// is refused. root must be non-empty: an empty root would resolve to the
// daemon's own working directory.
func ReadMarkdown(root, rel string) (MarkdownFile, error) {
	if !isMarkdownName(rel) {
		return MarkdownFile{}, fmt.Errorf("markdown: %q is not a .md or .markdown file", rel)
	}
	return readDocument(root, rel, isMarkdownName, "markdown")
}

// ReadDeliverable returns one document an agent left in a thread's deliverables
// folder, markdown or html. rel must be that folder's own file: a path outside
// it, or one nested deeper, is refused.
func ReadDeliverable(root, threadID, rel string) (MarkdownFile, error) {
	if root == "" || threadID == "" || threadID == "." || threadID == ".." || strings.ContainsAny(threadID, `/\`) {
		return MarkdownFile{}, fmt.Errorf("deliverable: thread %q is not a valid id", threadID)
	}
	if path.Dir(path.Clean(filepath.ToSlash(rel))) != path.Join(DeliverablesDir, threadID) {
		return MarkdownFile{}, fmt.Errorf("deliverable: %q is not a deliverable of thread %s", rel, threadID)
	}
	return readDocument(root, rel, isDeliverableName, "deliverable")
}

// readDocument reads one text document under root, which ok must accept, and
// refuses anything that resolves outside root or to a symlink's escape.
func readDocument(root, rel string, ok func(string) bool, kind string) (MarkdownFile, error) {
	if root == "" {
		return MarkdownFile{}, fmt.Errorf("%s: no working directory for this thread", kind)
	}
	base, err := filepath.Abs(root)
	if err != nil {
		return MarkdownFile{}, err
	}
	if base, err = filepath.EvalSymlinks(base); err != nil {
		return MarkdownFile{}, fmt.Errorf("markdown: working directory: %w", err)
	}
	full := filepath.Join(base, filepath.FromSlash(rel))
	if filepath.IsAbs(rel) {
		full = filepath.Clean(rel)
	}
	real, err := resolveInside(base, full, rel, ok, kind)
	if err != nil {
		return MarkdownFile{}, err
	}
	// Open first, then verify the descriptor. Checking a path and reopening it
	// leaves a window where a component can be swapped for a symlink out of the
	// root; reading through the verified descriptor does not.
	f, err := os.Open(real)
	if err != nil {
		return MarkdownFile{}, fmt.Errorf("%s %q: %w", kind, rel, err)
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return MarkdownFile{}, fmt.Errorf("%s %q: %w", kind, rel, err)
	}
	if !fi.Mode().IsRegular() {
		return MarkdownFile{}, fmt.Errorf("%s %q is not a file", kind, rel)
	}
	if fi.Size() > MaxMarkdownBytes {
		return MarkdownFile{}, fmt.Errorf("%s %q is too large to view (%d bytes, max %d)", kind, rel, fi.Size(), MaxMarkdownBytes)
	}
	// The descriptor must be the file the path resolves to inside root right now.
	again, err := resolveInside(base, full, rel, ok, kind)
	if err != nil {
		return MarkdownFile{}, err
	}
	ri, err := os.Stat(again)
	if err != nil {
		return MarkdownFile{}, fmt.Errorf("%s %q: %w", kind, rel, err)
	}
	if !os.SameFile(fi, ri) {
		return MarkdownFile{}, fmt.Errorf("%s %q changed while it was being opened", kind, rel)
	}
	// Bound the read too: the file may have grown since Stat.
	data, err := io.ReadAll(io.LimitReader(f, MaxMarkdownBytes+1))
	if err != nil {
		return MarkdownFile{}, err
	}
	if len(data) > MaxMarkdownBytes {
		return MarkdownFile{}, fmt.Errorf("%s %q grew past %d bytes while reading", kind, rel, MaxMarkdownBytes)
	}
	relOut, err := filepath.Rel(base, again)
	if err != nil {
		return MarkdownFile{}, err
	}
	return MarkdownFile{Path: filepath.ToSlash(relOut), Size: fi.Size(), Text: string(data)}, nil
}

// resolveInside resolves full through symlinks and checks the result is a
// file ok accepts inside base. base must already be symlink-resolved.
func resolveInside(base, full, rel string, ok func(string) bool, kind string) (string, error) {
	real, err := filepath.EvalSymlinks(full)
	if err != nil {
		return "", fmt.Errorf("%s %q: %w", kind, rel, err)
	}
	if !within(base, real) {
		return "", fmt.Errorf("%s %q is outside the working directory", kind, rel)
	}
	if !ok(real) {
		return "", fmt.Errorf("%s %q resolves to a file of the wrong kind", kind, rel)
	}
	return real, nil
}

// isDeliverableName reports whether a file in a deliverables folder is shown.
func isDeliverableName(p string) bool {
	return isMarkdownName(p) || strings.EqualFold(filepath.Ext(p), ".html")
}

func isMarkdownName(p string) bool {
	switch strings.ToLower(filepath.Ext(p)) {
	case ".md", ".markdown":
		return true
	}
	return false
}

// within reports whether p is base or lies beneath it. Both must already be
// symlink-resolved.
func within(base, p string) bool {
	return p == base || strings.HasPrefix(p, strings.TrimSuffix(base, string(os.PathSeparator))+string(os.PathSeparator))
}
