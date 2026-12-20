package transport

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/agenttunnel/agenttunnel-go/internal/artifact"
	"github.com/agenttunnel/agenttunnel-go/internal/contracts"
	"github.com/agenttunnel/agenttunnel-go/internal/files"
	"github.com/agenttunnel/agenttunnel-go/internal/worktree"
)

// Artifacts are the recorded outputs of stages (see internal/artifact). The
// helpers here serve every producer and consumer: recording one, writing its
// readable copies into a thread's checkout, and recording what a turn was sent.

// recordArtifact appends a to ledger and writes its readable copies into its
// thread's checkout. An artifact whose thread belongs to a project is linked to
// that project, so the project's artifacts can brief a new thread. The copies
// are best effort: a failure is audit-logged, and the record stands because it
// is already in the ledger.
func (d *Dispatcher) recordArtifact(ctx context.Context, ledger string, a artifact.Artifact) (artifact.Artifact, error) {
	if a.ProjectID == "" && a.ThreadID != "" {
		if st, err := d.engine.State(ctx, contracts.ThreadID(a.ThreadID)); err == nil && st.Exists && !st.General {
			a.ProjectID = st.ProjectID
		}
	}
	rec, err := d.artifacts.Append(ledger, a)
	if err != nil {
		return artifact.Artifact{}, err
	}
	if rec.ThreadID != "" {
		if _, err := d.writeArtifactCopies(ctx, rec, rec.ThreadID); err != nil {
			d.auditLog("artifact.copy.failed", map[string]any{"artifactId": rec.ID, "threadId": rec.ThreadID, "error": err.Error()})
		}
	}
	return rec, nil
}

// writeArtifactCopies writes a's markdown and HTML copies into threadID's
// deliverables folder, where the Deliverables page lists them. Only a thread with
// a declared worktree gets copies: any other folder is the user's own, and the
// copies would land in their tree. It returns the markdown path, or "" when no
// copy was written.
func (d *Dispatcher) writeArtifactCopies(ctx context.Context, a artifact.Artifact, threadID string) (string, error) {
	st, err := d.engine.State(ctx, contracts.ThreadID(threadID))
	if err != nil {
		return "", err
	}
	if !st.Exists {
		return "", fmt.Errorf("thread %s was deleted", threadID)
	}
	if st.Worktree == nil {
		return "", nil
	}
	workdir := d.stateWorkdir(st)
	if workdir == "" {
		return "", fmt.Errorf("thread %s has no checkout", threadID)
	}
	root, err := os.OpenRoot(workdir)
	if err != nil {
		return "", err
	}
	defer root.Close()
	dir := filepath.Join(files.DeliverablesDir, threadID)
	if err := root.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	if err := ensureDeliverablesIgnore(root); err != nil {
		return "", err
	}
	md := artifact.Markdown(a)
	base := artifactFileBase(a)
	if err := writeFileIn(root, dir, base+".md", []byte(md)); err != nil {
		return "", err
	}
	title := a.Title
	if title == "" {
		title = a.ID
	}
	if err := writeFileIn(root, dir, base+".html", []byte(artifact.HTML(title, md))); err != nil {
		return "", err
	}
	return filepath.Join(workdir, dir, base+".md"), nil
}

// artifactFileBase names an artifact's copies: the node, the revision it is,
// and its id, so every revision keeps its own file. A node name the store would
// refuse is never interpolated into a path.
func artifactFileBase(a artifact.Artifact) string {
	node := a.Node
	if node == "" || !artifact.ValidNode(node) {
		node = "stage"
	}
	return fmt.Sprintf("artifact-%s-r%d-%s", node, a.Revision, a.ID)
}

// ensureDeliverablesIgnore writes .deliverables/.gitignore holding "*" when it is
// missing, so the copies never show up as changes in the user's repository. An
// existing file, the user's own included, is left alone.
func ensureDeliverablesIgnore(root *os.Root) error {
	const name = files.DeliverablesDir + "/.gitignore"
	_, err := root.Lstat(name)
	switch {
	case err == nil:
		return nil
	case !errors.Is(err, fs.ErrNotExist):
		return err
	}
	return writeFileIn(root, files.DeliverablesDir, ".gitignore", []byte("*\n"))
}

// writeFileIn writes data as name inside dir of root, through a temporary file
// renamed into place. Every step goes through the root, so a symlink the agent
// left in the checkout can never send the write outside it, and rename replaces
// whatever name holds, a symlink included, so the bytes never pass through a link.
func writeFileIn(root *os.Root, dir, name string, data []byte) error {
	tmp := filepath.Join(dir, ".artifact-"+randomHex()+".tmp")
	f, err := root.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return err
	}
	_, err = f.Write(data)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = root.Rename(tmp, filepath.Join(dir, name))
	}
	if err != nil {
		_ = root.Remove(tmp)
	}
	return err
}

func randomHex() string {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic(err) // the system random source does not fail in practice
	}
	return hex.EncodeToString(b[:])
}

// recordDelivery records that arts went to threadID as the input of its turn,
// whose text is text. It runs before the turn is sent, so a delivery that cannot
// be recorded sends nothing. An artifact no thread produced (a task, a decision)
// gets its readable copies in the first thread that receives it.
func (d *Dispatcher) recordDelivery(ctx context.Context, ledger, threadID, text string, arts []artifact.Artifact) (artifact.Delivery, error) {
	if d.artifacts == nil {
		return artifact.Delivery{}, errors.New("artifacts are unavailable")
	}
	led, err := d.artifacts.List(ledger)
	if err != nil {
		return artifact.Delivery{}, err
	}
	seen := map[string]bool{}
	for _, dl := range led.Deliveries {
		for _, id := range dl.Artifacts {
			seen[id] = true
		}
	}
	ids := make([]string, 0, len(arts))
	for _, a := range arts {
		ids = append(ids, a.ID)
	}
	del, err := d.artifacts.Deliver(ledger, artifact.Delivery{ThreadID: threadID, Artifacts: ids, PromptSHA256: sha256Hex(text)})
	if err != nil {
		return artifact.Delivery{}, err
	}
	for _, a := range arts {
		if a.ThreadID != "" || seen[a.ID] {
			continue
		}
		if _, err := d.writeArtifactCopies(ctx, a, threadID); err != nil {
			d.auditLog("artifact.copy.failed", map[string]any{"artifactId": a.ID, "threadId": threadID, "error": err.Error()})
		}
	}
	return del, nil
}

// setLedgerHead records head on the thread a pipeline ledger is named by and on
// the stage thread that wrote it, so verification catches a truncated tail even
// when the root thread is gone. A missing thread keeps the head it last recorded.
func (d *Dispatcher) setLedgerHead(ctx context.Context, ledger string, source contracts.ThreadID, head string) error {
	if d.engine == nil || head == "" {
		return nil
	}
	ids := []contracts.ThreadID{contracts.ThreadID(ledger)}
	if source != "" && source != ids[0] {
		ids = append(ids, source)
	}
	for _, id := range ids {
		if id == "" {
			continue
		}
		st, err := d.engine.State(ctx, id)
		if err != nil {
			return err
		}
		if !st.Exists {
			continue
		}
		if err := d.engine.Dispatch(ctx, contracts.Command{
			ID: d.nextID(), Type: contracts.CmdArtifactHeadSet, ThreadID: id,
			ArtifactHead: &contracts.ArtifactHeadSet{Head: head},
		}); err != nil {
			return err
		}
	}
	return nil
}

// artifactChanges is the change record of a snapshot. A nil snapshot (a
// checkout that is not a git repository) records none.
func artifactChanges(s *worktree.Snapshot) *artifact.Changes {
	if s == nil {
		return nil
	}
	c := &artifact.Changes{
		Branch: s.Branch, Head: s.Head, Base: s.Base, Patch: string(s.Patch),
		PatchSHA256: s.PatchSHA256, PatchTruncated: s.PatchTruncated,
	}
	for _, f := range s.Files {
		c.Files = append(c.Files, artifact.FileChange{Path: f.Path, Added: f.Added, Removed: f.Removed})
	}
	return c
}

func sha256Hex(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}
