package transport

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/agenttunnel/agenttunnel-go/internal/toolbox"
)

func TestContextToolSavesACardOwnedByTheCaller(t *testing.T) {
	eng, disp := newCommandFixture(t)
	srv := httptest.NewServer(NewServer(disp, eng, disp.runner, "", toolbox.New(), nil).Handler())
	t.Cleanup(srv.Close)

	status, reply := postReviewCall(t, srv.URL, map[string]any{
		"threadId": "t1", "agentId": "agent-exec", "kind": "context",
		"name": "Schema", "text": "ids are ULIDs",
	})
	if status != http.StatusOK || reply["ok"] != true {
		t.Fatalf("status = %d, reply = %+v", status, reply)
	}
	state, _ := eng.State(context.Background(), "t1")
	if state.Shared["Schema"] != "ids are ULIDs" || state.SharedAuthors["Schema"] != "agent-exec" {
		t.Fatalf("shared = %v, authors = %v", state.Shared, state.SharedAuthors)
	}

	// A card without text is the agent's mistake, so it reads as a bad request.
	if status, _ := postReviewCall(t, srv.URL, map[string]any{
		"threadId": "t1", "agentId": "agent-exec", "kind": "context", "name": "Empty",
	}); status != http.StatusBadRequest {
		t.Fatalf("empty card status = %d, want 400", status)
	}
}
