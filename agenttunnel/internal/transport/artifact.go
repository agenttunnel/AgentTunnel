package transport

import (
	"context"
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
// thread's checkout. The copies are best effort: a failure is audit-logged, and
// the record stands because it is already in the ledger.
func (d *Dispatcher) recordArtifact(ctx context.Context, ledger string, a artifact.Artifact) (artifact.Artifact, error) {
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
// deliverables folder, where the Deliverables page lists them. It returns the
// markdown path.
func (d *Dispatcher) writeArtifactCopies(ctx context.Context, a artifact.Artifact, threadID string) (string, error) {
	dir, err := d.threadDeliverablesDir(ctx, contracts.ThreadID(threadID))
	if err != nil {
		return "", err
	}
	md := artifact.Markdown(a)
	base := artifactFileBase(a)
	if err := writeFileIn(dir, base+".md", []byte(md)); err != nil {
		return "", err
	}
	title := a.Title
	if title == "" {
		title = a.ID
	}
	if err := writeFileIn(dir, base+".html", []byte(artifact.HTML(title, md))); err != nil {
		return "", err
	}
	return filepath.Join(dir, base+".md"), nil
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

// threadDeliverablesDir is the deliverables folder of a thread's checkout,
// created when missing.
func (d *Dispatcher) threadDeliverablesDir(ctx context.Context, tid contracts.ThreadID) (string, error) {
	st, err := d.engine.State(ctx, tid)
	if err != nil {
		return "", err
	}
	if !st.Exists {
		return "", fmt.Errorf("thread %s was deleted", tid)
	}
	root := d.stateWorkdir(st)
	if root == "" {
		return "", fmt.Errorf("thread %s has no checkout", tid)
	}
	return ensureRealDir(root, files.DeliverablesDir, string(tid))
}

// ensureRealDir returns root joined with parts, creating each folder that is
// missing. Every element must be a plain folder: a symlink the agent left in the
// checkout is refused, never followed out of it.
func ensureRealDir(root string, parts ...string) (string, error) {
	dir := root
	for _, p := range parts {
		dir = filepath.Join(dir, p)
		fi, err := os.Lstat(dir)
		switch {
		case errors.Is(err, fs.ErrNotExist):
			if err := os.Mkdir(dir, 0o755); err != nil {
				return "", err
			}
		case err != nil:
			return "", err
		case !fi.IsDir():
			return "", fmt.Errorf("%s is not a folder inside the checkout", dir)
		}
	}
	return dir, nil
}

// writeFileIn writes data as name inside dir, through a temporary file renamed
// into place. Rename replaces whatever name holds, a symlink included, so the
// bytes never pass through a link.
func writeFileIn(dir, name string, data []byte) error {
	tmp, err := os.CreateTemp(dir, ".artifact-*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	err = tmp.Chmod(0o644)
	if _, werr := tmp.Write(data); err == nil {
		err = werr
	}
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(tmpName, filepath.Join(dir, name))
	}
	if err != nil {
		_ = os.Remove(tmpName)
	}
	return err
}

// recordDelivery records that arts went to threadID as the input of its turn,
// whose text is text. An artifact no thread produced (a task, a decision) gets
// its readable copies in the first thread that receives it.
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
