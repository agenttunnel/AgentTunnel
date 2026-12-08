package transport

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A thread's deliverables live in its own checkout. deliverable.list finds
// them across threads, names the project, and the path it returns opens
// through markdown.read on the same thread.
func TestDeliverableListFindsEveryThreadsTurns(t *testing.T) {
	f := newWorktreeFixture(t)
	id := f.createThread("Feature", true)
	f.createThread("No deliverables", false)
	ref := *f.state(id).Worktree

	dir := filepath.Join(ref.Path, ".deliverables", string(id))
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "turn-1.md"), []byte("# Plan\n\nship it\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	out, err := json.Marshal(f.mustCall("deliverable.list", map[string]any{}))
	if err != nil {
		t.Fatal(err)
	}
	var got struct {
		Deliverables []struct {
			ProjectID string `json:"projectId"`
			ThreadID  string `json:"threadId"`
			Path      string `json:"path"`
			Name      string `json:"name"`
		} `json:"deliverables"`
	}
	if err := json.Unmarshal(out, &got); err != nil {
		t.Fatalf("decode %s: %v", out, err)
	}
	if len(got.Deliverables) != 1 {
		t.Fatalf("deliverable.list = %s; want exactly the one turn", out)
	}
	entry := got.Deliverables[0]
	if entry.ThreadID != string(id) || entry.ProjectID != f.projectID || entry.Name != "turn-1.md" {
		t.Fatalf("entry = %+v", entry)
	}

	read, err := json.Marshal(f.mustCall("markdown.read", map[string]any{"threadId": entry.ThreadID, "path": entry.Path}))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(read), "ship it") {
		t.Fatalf("markdown.read on the listed path missed the text: %s", read)
	}
}
