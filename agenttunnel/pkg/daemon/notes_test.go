package daemon

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/agenttunnel/agenttunnel-go/internal/contracts"
)

// notes.start files the raw minutes in the knowledge graph, opens a notes
// thread whose transcript shows the minutes as written, and runs its lead on
// the requirements brief, which names the notes node and every project the
// lead may explore.
func TestNotesStartFilesMinutesAndBriefsTheLead(t *testing.T) {
	f := newScheduleDaemon(t, t.TempDir())
	c, _ := dialWS(t, f.Daemon)
	watch := watchEngine(f.Daemon)
	t.Cleanup(watch.close)

	var proj struct {
		Project struct {
			ID string `json:"id"`
		} `json:"project"`
	}
	json.Unmarshal(call(t, c, "p1", "project.create", map[string]any{"name": "Web", "path": t.TempDir()}), &proj)
	call(t, c, "p2", "project.create", map[string]any{"name": "Billing", "path": t.TempDir()})

	minutes := "- Ana: invoices must support EUR\n- Decided: ship SSO in Q1"
	var started struct {
		ThreadID contracts.ThreadID `json:"threadId"`
		NodeID   string             `json:"nodeId"`
	}
	json.Unmarshal(call(t, c, "n", "notes.start", map[string]any{
		"projectId": proj.Project.ID, "title": "Weekly sync", "text": minutes,
	}), &started)
	if started.ThreadID == "" || started.NodeID == "" {
		t.Fatalf("notes.start returned %+v", started)
	}
	watch.wait(t, "notes turn end", waitForTurnEnd(started.ThreadID))

	var node struct {
		Node struct {
			Kind, Title, Body, ProjectID, ThreadID string
		}
	}
	json.Unmarshal(call(t, c, "k", "knowledge.node", map[string]any{"id": started.NodeID}), &node)
	if node.Node.Kind != "notes" || node.Node.Title != "Weekly sync" || node.Node.Body != minutes ||
		node.Node.ProjectID != proj.Project.ID || node.Node.ThreadID != string(started.ThreadID) {
		t.Fatalf("notes node = %+v", node.Node)
	}

	st, err := f.Engine.State(context.Background(), started.ThreadID)
	if err != nil {
		t.Fatal(err)
	}
	if st.Title != "Notes: Weekly sync" || st.ProjectID != proj.Project.ID {
		t.Fatalf("thread = %q in %q", st.Title, st.ProjectID)
	}
	if len(st.Messages) == 0 || st.Messages[0].Text != minutes {
		t.Fatalf("transcript does not open with the minutes: %+v", st.Messages)
	}

	prompt := f.promptFor(t, started.ThreadID)
	for _, want := range []string{
		"engineering requirements",
		"derived_from:" + started.NodeID,
		"--project <project id>",
		"Billing",
		"## Meeting notes\n" + minutes,
	} {
		if !strings.Contains(prompt, want) {
			t.Fatalf("lead prompt lacks %q:\n%s", want, prompt)
		}
	}
}

func TestNotesStartRefusesEmptyNotesAndUnknownProject(t *testing.T) {
	d := newTestDaemon(t)
	c, _ := dialWS(t, d)
	for _, params := range []map[string]any{
		{"text": "   "},
		{"text": "minutes", "projectId": "pr_missing"},
	} {
		if err := callErr(t, c, "n", "notes.start", params); err == nil {
			t.Fatalf("notes.start %v succeeded", params)
		}
	}
	if threads, _ := d.Engine.Threads(context.Background()); len(threads) != 0 {
		t.Fatalf("a refused notes.start left threads: %v", threads)
	}
}
