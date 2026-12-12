package transport

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/agenttunnel/agenttunnel-go/internal/knowledge"
	"github.com/agenttunnel/agenttunnel-go/internal/toolbox"
)

// kgSearchLimit bounds the nodes one kg-search prints, and kgBodyClip each
// node's body in it: an agent reads the rest by searching narrower.
const (
	kgSearchLimit = 12
	kgBodyClip    = 600
)

var errKnowledgeOff = errors.New("the knowledge graph is unavailable")

// KnowledgeGraphView is the whole graph as the Knowledge page draws it: node
// summaries (no bodies) and every link between them.
type KnowledgeGraphView struct {
	Kinds []string         `json:"kinds"`
	Nodes []knowledge.Node `json:"nodes"`
	Edges []knowledge.Edge `json:"edges"`
}

// KnowledgeNodeView is one node with its body and the links touching it.
type KnowledgeNodeView struct {
	Node  knowledge.Node   `json:"node"`
	Edges []knowledge.Edge `json:"edges"`
}

// handleKnowledge serves the read-only knowledge RPCs. Bodies travel only with
// knowledge.node, so the page's list stays small however long the notes are.
func (d *Dispatcher) handleKnowledge(req Request) (any, error) {
	if d.knowledge == nil {
		return nil, errKnowledgeOff
	}
	switch req.Method {
	case "knowledge.graph":
		var p struct {
			ProjectID string `json:"projectId"`
		}
		if err := decode(req.Params, &p); err != nil {
			return nil, err
		}
		nodes, edges := d.knowledge.Snapshot(p.ProjectID)
		return KnowledgeGraphView{Kinds: knowledge.Kinds, Nodes: nodes, Edges: edges}, nil
	default:
		var p struct {
			ID string `json:"id"`
		}
		if err := decode(req.Params, &p); err != nil {
			return nil, err
		}
		n, edges, ok := d.knowledge.Get(p.ID)
		if !ok {
			return nil, fmt.Errorf("no knowledge node %q", p.ID)
		}
		return KnowledgeNodeView{Node: n, Edges: edges}, nil
	}
}

// handleKnowledgeCall files, links or searches nodes for an agent. Any agent
// may call it: findings come from subagents as much as from the lead. A new
// node is stamped with the caller's thread and that thread's project.
func (s *Server) handleKnowledgeCall(w http.ResponseWriter, r *http.Request, req toolCallRequest) {
	g := s.disp.knowledge
	if g == nil {
		http.Error(w, errKnowledgeOff.Error(), http.StatusServiceUnavailable)
		return
	}
	var reply any
	var err error
	switch toolbox.Kind(req.Kind) {
	case toolbox.KindKnowledgeAdd:
		reply, err = s.knowledgeAdd(r, req)
	case toolbox.KindKnowledgeLink:
		reply, err = knowledgeLink(g, req)
	default:
		reply = map[string]any{"text": renderSearch(g, req.Text)}
	}
	if err != nil {
		status := http.StatusInternalServerError
		if errors.Is(err, knowledge.ErrInvalid) {
			status = http.StatusBadRequest
		}
		http.Error(w, err.Error(), status)
		return
	}
	s.disp.auditLog("tool", map[string]any{
		"kind": req.Kind, "agentId": string(req.AgentID), "threadId": string(req.ThreadID),
	})
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(reply)
}

func (s *Server) knowledgeAdd(r *http.Request, req toolCallRequest) (any, error) {
	links, err := parseLinks(req.Links)
	if err != nil {
		return nil, err
	}
	projectID := ""
	if st, err := s.engine.State(r.Context(), req.ThreadID); err == nil {
		projectID = st.ProjectID
	}
	author := string(req.AgentID)
	if author == "" {
		author = "orchestrator"
	}
	n, err := s.disp.knowledge.Add(knowledge.Node{
		Kind: req.NodeKind, Title: req.Title, Body: req.Text,
		ProjectID: projectID, ThreadID: string(req.ThreadID), Author: author,
	}, links...)
	if err != nil {
		return nil, err
	}
	return map[string]any{"id": n.ID}, nil
}

func knowledgeLink(g *knowledge.Graph, req toolCallRequest) (any, error) {
	links, err := parseLinks(req.Links)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(req.Node) == "" || len(links) == 0 {
		return nil, fmt.Errorf("%w: --node and at least one --link are required", knowledge.ErrInvalid)
	}
	for _, l := range links {
		if _, err := g.Link(strings.TrimSpace(req.Node), l.To, l.Rel); err != nil {
			return nil, err
		}
	}
	return map[string]any{"ok": true}, nil
}

// parseLinks reads each "rel:node" or bare "node" a --link flag carried.
func parseLinks(raw []string) ([]knowledge.Edge, error) {
	var out []knowledge.Edge
	for _, l := range raw {
		l = strings.TrimSpace(l)
		if l == "" {
			continue
		}
		rel, to, found := strings.Cut(l, ":")
		if !found {
			rel, to = "", l
		}
		if strings.TrimSpace(to) == "" {
			return nil, fmt.Errorf("%w: link %q names no node", knowledge.ErrInvalid, l)
		}
		out = append(out, knowledge.Edge{To: strings.TrimSpace(to), Rel: rel})
	}
	return out, nil
}

// renderSearch prints the newest matching nodes for an agent to read, each
// with its links, so the agent can follow them with a narrower search.
func renderSearch(g *knowledge.Graph, query string) string {
	nodes := g.Search(query, kgSearchLimit)
	if len(nodes) == 0 {
		return "no matching knowledge"
	}
	ids := make([]string, len(nodes))
	for i, n := range nodes {
		ids[i] = n.ID
	}
	edges := g.Neighbors(ids...)
	var b strings.Builder
	for i, n := range nodes {
		if i > 0 {
			b.WriteString("\n")
		}
		fmt.Fprintf(&b, "%s [%s] %s\n", n.ID, n.Kind, n.Title)
		var where []string
		if n.ProjectID != "" {
			where = append(where, "project "+n.ProjectID)
		}
		if n.ThreadID != "" {
			where = append(where, "thread "+n.ThreadID)
		}
		if len(where) > 0 {
			fmt.Fprintf(&b, "  (%s)\n", strings.Join(where, ", "))
		}
		if body := strings.TrimSpace(n.Body); body != "" {
			if len(body) > kgBodyClip {
				body = strings.ToValidUTF8(body[:kgBodyClip], "") + fmt.Sprintf(" [clipped, %d bytes total]", len(n.Body))
			}
			b.WriteString("  " + strings.ReplaceAll(body, "\n", "\n  ") + "\n")
		}
		for _, e := range edges {
			switch n.ID {
			case e.From:
				fmt.Fprintf(&b, "  -> %s %s\n", e.Rel, e.To)
			case e.To:
				fmt.Fprintf(&b, "  <- %s %s\n", e.Rel, e.From)
			}
		}
	}
	return strings.TrimRight(b.String(), "\n")
}

// registerKnowledgeHandlers routes the RPC methods owned by this file.
func (d *Dispatcher) registerKnowledgeHandlers(m map[string]handler) {
	addHandler(m, "knowledge.graph", d.rpcKnowledge)
	addHandler(m, "knowledge.node", d.rpcKnowledge)
}

func (d *Dispatcher) rpcKnowledge(ctx context.Context, req Request) (any, error) {
	return d.handleKnowledge(req)
}
