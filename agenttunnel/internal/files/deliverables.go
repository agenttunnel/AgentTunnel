package files

import (
	"errors"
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
	if root == "" || threadID == "" || threadID == "." || threadID == ".." || strings.ContainsAny(threadID, `/\`) {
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
