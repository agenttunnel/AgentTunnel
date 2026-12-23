// Package artifact keeps the outputs of workflow stages as an append-only,
// hash-chained ledger. Each stage writes an Artifact, and the next stage reads
// the ones it consumes, so every hand-off can be audited after the fact.
package artifact

import (
	"time"

	"github.com/agenttunnel/agenttunnel-go/internal/contracts"
)

// Kind names the stage that produced an artifact.
type Kind string

const (
	KindTask      Kind = "task"
	KindDesign    Kind = "design"
	KindPlan      Kind = "plan"
	KindImplement Kind = "implement"
	KindReview    Kind = "review"
	KindCompare   Kind = "compare"
	KindDecision  Kind = "decision"
)

// FileChange is one file touched by a stage, with its line counts.
type FileChange struct {
	Path    string `json:"path"`
	Added   int    `json:"added"`
	Removed int    `json:"removed"`
}

// Changes is the code a stage produced: the branch it worked on, the commit
// it ended at, the base it diverged from, and the patch between them.
type Changes struct {
	Branch         string       `json:"branch,omitempty"`
	Head           string       `json:"head,omitempty"`
	Base           string       `json:"base,omitempty"`
	Files          []FileChange `json:"files,omitempty"`
	Patch          string       `json:"patch,omitempty"`
	PatchSHA256    string       `json:"patchSha256,omitempty"`
	PatchTruncated bool         `json:"patchTruncated,omitempty"`
}

// Artifact is one stage output. The store assigns Ledger, Seq, Revision,
// CreatedAt, PrevHash, Hash and ID on Append; callers set the rest.
type Artifact struct {
	ID       string `json:"id"`
	Ledger   string `json:"ledger"`
	Seq      int    `json:"seq"`
	Kind     Kind   `json:"kind"`
	Node     string `json:"node,omitempty"`
	Title    string `json:"title,omitempty"`
	Revision int    `json:"revision"`
	// ProjectID is the project the artifact is linked to: the project of the
	// thread that produced it. Empty for a General thread or a thread with none.
	ProjectID string `json:"projectId,omitempty"`
	ThreadID  string `json:"threadId"`
	Turn      int    `json:"turn"`
	Author    string `json:"author"`
	// AgentID and Role name the agent that produced the reply, when a reply did.
	AgentID       string                  `json:"agentId,omitempty"`
	Role          string                  `json:"role,omitempty"`
	Runtimes      []contracts.LeadRuntime `json:"runtimes,omitempty"`
	Body          string                  `json:"body"`
	BodyTruncated bool                    `json:"bodyTruncated,omitempty"`
	Changes       *Changes                `json:"changes,omitempty"`
	Verdict       string                  `json:"verdict,omitempty"`
	Winner        string                  `json:"winner,omitempty"`
	Vars          map[string]string       `json:"vars,omitempty"`
	Failed        bool                    `json:"failed,omitempty"`
	Inputs        []string                `json:"inputs,omitempty"`
	CreatedAt     time.Time               `json:"createdAt"`
	PrevHash      string                  `json:"prevHash"`
	Hash          string                  `json:"hash"`
}

// Delivery records that the artifacts in a ledger were handed to a thread as
// the input of its next turn. PromptSHA256 is the hash of the prompt built
// from them.
type Delivery struct {
	Ledger       string    `json:"ledger"`
	Seq          int       `json:"seq"`
	ThreadID     string    `json:"threadId"`
	Artifacts    []string  `json:"artifacts"`
	PromptSHA256 string    `json:"promptSha256,omitempty"`
	CreatedAt    time.Time `json:"createdAt"`
	PrevHash     string    `json:"prevHash"`
	Hash         string    `json:"hash"`
}

// Ledger is the full content of one ledger, in chain order within each slice.
type Ledger struct {
	ID         string     `json:"id"`
	Artifacts  []Artifact `json:"artifacts"`
	Deliveries []Delivery `json:"deliveries"`
}

// Report is the result of Verify. Head is the hash of the last record that
// checked out; Records counts the records that did. Warning is set when a line
// does not parse but the chain continues past it cleanly, as after a crash that
// tore a write; the chain still verifies.
type Report struct {
	OK      bool   `json:"ok"`
	Problem string `json:"problem,omitempty"`
	Warning string `json:"warning,omitempty"`
	Head    string `json:"head"`
	Records int    `json:"records"`
}
