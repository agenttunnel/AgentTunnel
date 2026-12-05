package transport

import (
	"context"
	"encoding/json"
	"net/http"
	"path/filepath"
	"strings"
	"testing"

	"github.com/agenttunnel/agenttunnel-go/internal/contextstore"
	"github.com/agenttunnel/agenttunnel-go/internal/contracts"
	"github.com/agenttunnel/agenttunnel-go/internal/domain"
	"github.com/agenttunnel/agenttunnel-go/internal/knowledge"
	"github.com/agenttunnel/agenttunnel-go/internal/logstore"
	"github.com/agenttunnel/agenttunnel-go/internal/orchestrator"
	"github.com/agenttunnel/agenttunnel-go/internal/toolbox"
)

func newKnowledgeFixture(t *testing.T) (*domain.Engine, *Dispatcher, *Server) {
	t.Helper()
	eng := domain.NewEngine(domain.NewMemoryStore(), nil)
	eng.Start(context.Background())
	t.Cleanup(eng.Close)
	runner := orchestrator.NewRunner(orchestrator.Deps{
		Engine: eng, Logs: logstore.New(t.TempDir()), Mailbox: contextstore.NewMailbox(),
	})
	graph := knowledge.Open(filepath.Join(t.TempDir(), "graph.jsonl"), nil)
	disp := NewDispatcher(DispatcherDeps{Engine: eng, Runner: runner, Knowledge: graph})
	return eng, disp, NewServer(disp, eng, runner, "", toolbox.New(), nil)
}

func TestKnowledgeToolsFileLinkAndFindAcrossAgents(t *testing.T) {
	ctx := context.Background()
	eng, disp, srv := newKnowledgeFixture(t)
	if err := eng.Dispatch(ctx, contracts.Command{
		ID: "c1", Type: contracts.CmdThreadCreate, ThreadID: "t1", ProjectID: "p1",
	}); err != nil {
		t.Fatal(err)
	}

	add := func(body string) string {
		t.Helper()
		rec := postLocalToolCall(t, srv, body)
		if rec.Code != http.StatusOK {
			t.Fatalf("kg-add = %d: %s", rec.Code, rec.Body.String())
		}
		var reply struct{ ID string }
		_ = json.Unmarshal(rec.Body.Bytes(), &reply)
		if !strings.HasPrefix(reply.ID, "kn_") {
			t.Fatalf("kg-add reply: %s", rec.Body.String())
		}
		return reply.ID
	}
	req := add(`{"threadId":"t1","agentId":"orchestrator","kind":"kg-add","nodeKind":"requirement","title":"Rate limit the login endpoint"}`)
	// A subagent files a finding linked back to the requirement.
	find := add(`{"threadId":"t1","agentId":"agent-scout","kind":"kg-add","nodeKind":"finding","title":"Login has no limiter","text":"handlers/login.go never counts attempts","links":["supports:` + req + `"]}`)

	res, err := disp.Handle(ctx, Request{Method: "knowledge.node", Params: json.RawMessage(`{"id":"` + find + `"}`)})
	if err != nil {
		t.Fatal(err)
	}
	view := res.(KnowledgeNodeView)
	if view.Node.ProjectID != "p1" || view.Node.ThreadID != "t1" || view.Node.Author != "agent-scout" {
		t.Fatalf("node not stamped with its thread: %+v", view.Node)
	}
	if len(view.Edges) != 1 || view.Edges[0].To != req || view.Edges[0].Rel != "supports" {
		t.Fatalf("link: %+v", view.Edges)
	}

	rec := postLocalToolCall(t, srv, `{"threadId":"t1","agentId":"agent-other","kind":"kg-search","text":"login limiter"}`)
	var out struct{ Text string }
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	if !strings.Contains(out.Text, find+" [finding] Login has no limiter") || !strings.Contains(out.Text, "-> supports "+req) {
		t.Fatalf("search output:\n%s", out.Text)
	}

	graph, err := disp.Handle(ctx, Request{Method: "knowledge.graph", Params: json.RawMessage(`{}`)})
	if err != nil {
		t.Fatal(err)
	}
	g := graph.(KnowledgeGraphView)
	if len(g.Nodes) != 2 || len(g.Edges) != 1 || g.Nodes[1].Body != "" {
		t.Fatalf("graph view: %+v", g)
	}
}

func TestKnowledgeToolRefusesBadInputAsBadRequest(t *testing.T) {
	_, _, srv := newKnowledgeFixture(t)
	for _, body := range []string{
		`{"threadId":"t1","kind":"kg-add","nodeKind":"idea","title":"x"}`,
		`{"threadId":"t1","kind":"kg-add","nodeKind":"finding","title":"x","links":["supports:kn_missing"]}`,
		`{"threadId":"t1","kind":"kg-link","node":"kn_missing"}`,
	} {
		if rec := postLocalToolCall(t, srv, body); rec.Code != http.StatusBadRequest {
			t.Fatalf("%s = %d, want 400", body, rec.Code)
		}
	}
}
