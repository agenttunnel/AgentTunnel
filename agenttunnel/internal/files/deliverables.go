package files

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// DeliverablesDir is the folder inside a checkout where agents keep each
// thread's per-turn markdown output, under <DeliverablesDir>/<threadId>/.
const DeliverablesDir = ".deliverables"

// Deliverable is one markdown file a thread wrote into its checkout. Path is
// relative to the checkout root, so markdown.read can open it by thread id.
type Deliverable struct {
	ThreadID   string    `json:"threadId"`
	Path       string    `json:"path"`
	Name       string    `json:"name"`
	Size       int64     `json:"size"`
	ModifiedAt time.Time `json:"modifiedAt"`
}

// ListDeliverables returns the markdown files thread threadID wrote under root,
// newest first. It reads names and metadata only; the text is markdown.read's
// job. A missing folder means no deliverables, not an error. Symlinks and
// subfolders are skipped, so the listing never names anything outside the
// thread's own folder.
func ListDeliverables(root, threadID string) ([]Deliverable, error) {
	if root == "" || !validThreadID(threadID) {
		return nil, nil
	}
	rel := path.Join(DeliverablesDir, threadID)
	entries, err := os.ReadDir(filepath.Join(root, filepath.FromSlash(rel)))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	out := []Deliverable{}
	for _, e := range entries {
		if !e.Type().IsRegular() || !isDeliverableName(e.Name()) {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		out = append(out, Deliverable{
			ThreadID:   threadID,
			Path:       rel + "/" + e.Name(),
			Name:       e.Name(),
			Size:       info.Size(),
			ModifiedAt: info.ModTime(),
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ModifiedAt.After(out[j].ModifiedAt) })
	return out, nil
}

// WriteDeliverable files text as the markdown deliverable name in thread
// threadID's folder under root, creating the folder. It never overwrites: an
// existing file of that name is fs.ErrExist. The folder carries its own
// .gitignore, so daemon-written files stay out of the project's diffs, commits
// and checkpoint restores.
func WriteDeliverable(root, threadID, name, text string) (string, error) {
	if root == "" || !validThreadID(threadID) {
		return "", fmt.Errorf("deliverable: thread %q is not a valid id", threadID)
	}
	if name == "" || name != filepath.Base(name) || strings.ContainsAny(name, `/\`) || !isMarkdownName(name) {
		return "", fmt.Errorf("deliverable: %q is not a markdown file name", name)
	}
	dir := filepath.Join(root, DeliverablesDir, threadID)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	if err := IgnoreDeliverables(root); err != nil {
		return "", err
	}
	full := filepath.Join(dir, name)
	f, err := os.OpenFile(full, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return "", err
	}
	if _, err := f.WriteString(text); err != nil {
		f.Close()
		os.Remove(full)
		return "", err
	}
	if err := f.Close(); err != nil {
		os.Remove(full)
		return "", err
	}
	return path.Join(DeliverablesDir, threadID, name), nil
}

// IgnoreDeliverables writes root's DeliverablesDir/.gitignore ignoring
// everything, so deliverables stay out of the project's diffs, commits and
// checkpoint restores. An existing file is the user's and is left alone; a
// half-written one is removed so the next call retries.
func IgnoreDeliverables(root string) error {
	full := filepath.Join(root, DeliverablesDir, ".gitignore")
	f, err := os.OpenFile(full, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if errors.Is(err, fs.ErrExist) {
		return nil
	}
	if err != nil {
		return err
	}
	_, err = f.WriteString("*\n")
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		os.Remove(full)
	}
	return err
}

// validThreadID reports whether threadID names one folder under DeliverablesDir.
func validThreadID(threadID string) bool {
	return threadID != "" && threadID != "." && threadID != ".." && !strings.ContainsAny(threadID, `/\`)
}
