package transport

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/agenttunnel/agenttunnel-go/internal/contracts"
	"github.com/agenttunnel/agenttunnel-go/internal/knowledge"
)

// notesParams start a notes thread: the meeting's raw minutes, an optional
// title, and the project the thread lives in (empty runs it in the
// environment's default directory).
type notesParams struct {
	ProjectID string `json:"projectId"`
	Title     string `json:"title"`
	Text      string `json:"text"`
}

// startNotes turns meeting minutes into engineering requirements. The raw
// minutes are filed in the knowledge graph first, so they are kept even if the
// turn fails; then a new thread's lead runs the notes brief in the background.
// The transcript shows the minutes as the user wrote them; the lead reads them
// inside the brief.
func (d *Dispatcher) startNotes(ctx context.Context, p notesParams) (any, error) {
	if d.knowledge == nil {
		return nil, errKnowledgeOff
	}
	text := strings.TrimSpace(p.Text)
	if text == "" {
		return nil, errors.New("the notes are empty")
	}
	if p.ProjectID != "" {
		if _, err := d.projectPath(p.ProjectID); err != nil {
			return nil, err
		}
	}
	title := strings.TrimSpace(p.Title)
	if title == "" {
		title = "Meeting notes " + d.clock().Format("2006-01-02")
	}

	id := d.newThreadID()
	node, err := d.knowledge.Add(knowledge.Node{
		Kind: knowledge.KindNotes, Title: title, Body: text,
		ProjectID: p.ProjectID, ThreadID: string(id), Author: "user",
	})
	if err != nil {
		return nil, err
	}
	if err := d.engine.Dispatch(ctx, contracts.Command{
		ID: d.nextID(), Type: contracts.CmdThreadCreate, ThreadID: id,
		Title: "Notes: " + title, ProjectID: p.ProjectID, Owner: contracts.ThreadOwnerUser,
	}); err != nil {
		return nil, err
	}
	cmd := contracts.Command{ID: d.nextID(), Type: contracts.CmdTurnStart, ThreadID: id, Text: text}
	if _, err := d.startDetachedTurn(ctx, id, d.notesBrief(node.ID, p.ProjectID, text), cmd); err != nil {
		return nil, err
	}
	return map[string]any{"threadId": id, "nodeId": node.ID}, nil
}

// notesBrief is the lead's request for a notes turn: how to read the minutes,
// where to explore, and what to file in the knowledge graph.
func (d *Dispatcher) notesBrief(notesID, homeProject, minutes string) string {
	var b strings.Builder
	b.WriteString("These are a meeting's notes (minutes). Turn them into engineering requirements grounded in the code of the projects they touch. ")
	fmt.Fprintf(&b, "The raw notes are already filed in the knowledge graph as %s.\n\n", notesID)
	b.WriteString("Work in this order:\n")
	b.WriteString("1. Read the notes, and kg-search the knowledge graph for what is already known about each topic they raise.\n")
	b.WriteString("2. Decide which project each topic belongs to.\n")
	b.WriteString("3. Where a requirement depends on facts in a project's code (what exists today, what it would take, what it conflicts with), explore it. ")
	b.WriteString("In this thread's project, dispatch a planner. For another project, start a subthread there with --project <project id>. ")
	b.WriteString("Every exploration task must say: read only, change nothing, and file each finding with ")
	b.WriteString("`tool kg-add --kind finding --link supports:<requirement id>` (or contradicts:, answers:).\n")
	fmt.Fprintf(&b, "4. File each requirement with `tool kg-add --kind requirement --title \"<one line>\" --text \"<statement, rationale, acceptance criteria, the line of the notes it comes from>\" --link derived_from:%s` before you send explorers after it, so they can link to its id. ", notesID)
	fmt.Fprintf(&b, "File what the meeting decided as --kind decision and its open questions as --kind context, each with --link derived_from:%s.\n", notesID)
	b.WriteString("5. End with the requirements grouped by project. For each: its node id, the statement, its acceptance criteria, the findings that shaped it, and the questions still open.\n\n")
	b.WriteString("This turn produces requirements, not code: do not change any project.\n")
	if projects := d.projectLines(homeProject); projects != "" {
		b.WriteString("\nProjects in this environment:\n")
		b.WriteString(projects)
	}
	b.WriteString("\n## Meeting notes\n")
	b.WriteString(minutes)
	return b.String()
}

// projectLines lists every project as "- id: name (path)", marking home.
func (d *Dispatcher) projectLines(home string) string {
	if d.settings == nil {
		return ""
	}
	var b strings.Builder
	for _, p := range d.settings.Projects() {
		fmt.Fprintf(&b, "- %s: %s (%s)", p.ID, p.Name, p.Path)
		if p.ID == home {
			b.WriteString(" — this thread's project")
		}
		b.WriteString("\n")
	}
	return b.String()
}

// registerNotesHandlers routes the RPC methods owned by this file.
func (d *Dispatcher) registerNotesHandlers(m map[string]handler) {
	addHandler(m, "notes.start", d.rpcNotesStart)
}

func (d *Dispatcher) rpcNotesStart(ctx context.Context, req Request) (any, error) {
	var p notesParams
	if err := decode(req.Params, &p); err != nil {
		return nil, err
	}
	return d.startNotes(ctx, p)
}
