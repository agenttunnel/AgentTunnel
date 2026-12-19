package artifact

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

// ErrNotFound reports an artifact id with nothing stored under it.
var ErrNotFound = errors.New("not found")

const (
	maxBody  = 1 << 20   // bytes of Body kept; longer bodies are cut at a rune boundary
	maxPatch = 256 << 10 // bytes of Changes.Patch kept; PatchSHA256 still covers all of it
)

var idRe = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,63}$`)

// Store keeps each ledger as dir/<ledger>.jsonl: one JSON record per line, with
// artifacts and deliveries in a single hash chain. Records are appended with
// O_APPEND and synced, so a crash can at worst leave a torn last line, which
// Verify reports and later appends work around.
//
// Seq counts records across both kinds, starting at 1, so the chain has one
// position per line.
type Store struct {
	dir string
	now func() time.Time

	mu sync.Mutex
}

// record is one line of a ledger file. Exactly one field is set.
type record struct {
	Artifact *Artifact `json:"artifact,omitempty"`
	Delivery *Delivery `json:"delivery,omitempty"`
}

// chainPos returns the record's seq and hash, the position the next record chains from.
func (r record) chainPos() (int, string) {
	if r.Artifact != nil {
		return r.Artifact.Seq, r.Artifact.Hash
	}
	return r.Delivery.Seq, r.Delivery.Hash
}

// thread returns the thread a record belongs to and when it was written.
func (r record) thread() (string, time.Time) {
	if r.Artifact != nil {
		return r.Artifact.ThreadID, r.Artifact.CreatedAt
	}
	return r.Delivery.ThreadID, r.Delivery.CreatedAt
}

// entry is one line of a ledger file, parsed or not.
type entry struct {
	line int
	rec  record
	err  error
}

// Open returns the store rooted at dir, creating it when missing.
func Open(dir string) (*Store, error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	return &Store{dir: dir, now: time.Now}, nil
}

// Append adds a to ledger and returns the stored copy. If the newest artifact
// with the same node, thread and turn has the same content, that artifact is
// returned unchanged and nothing is written.
func (s *Store) Append(ledger string, a Artifact) (Artifact, error) {
	if !idRe.MatchString(ledger) {
		return Artifact{}, badLedger(ledger)
	}
	if !validKind(a.Kind) {
		return Artifact{}, fmt.Errorf("artifact kind %q is not allowed", a.Kind)
	}
	if a.Author != "agent" && a.Author != "user" {
		return Artifact{}, fmt.Errorf("artifact author %q is not allowed", a.Author)
	}
	a = clone(a)
	a.Ledger = ledger
	a.Body, a.BodyTruncated = capText(a.Body, maxBody, a.BodyTruncated)
	if c := a.Changes; c != nil {
		if c.Patch != "" {
			c.PatchSHA256 = sha256Text(c.Patch)
		}
		c.Patch, c.PatchTruncated = capText(c.Patch, maxPatch, c.PatchTruncated)
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	entries, newline, err := s.entries(ledger)
	if err != nil {
		return Artifact{}, err
	}
	var (
		seq      int
		prev     string
		revision = 1
		newest   *Artifact
	)
	for _, e := range entries {
		if e.err != nil {
			continue
		}
		seq, prev = e.rec.chainPos()
		prior := e.rec.Artifact
		if prior == nil || prior.Node != a.Node || prior.ThreadID != a.ThreadID {
			continue
		}
		revision++
		if prior.Turn == a.Turn {
			newest = prior
		}
	}
	if newest != nil {
		same, err := sameContent(*newest, a)
		if err != nil {
			return Artifact{}, err
		}
		if same {
			return clone(*newest), nil
		}
	}

	a.Seq = seq + 1
	a.Revision = revision
	a.CreatedAt = s.now().UTC().Round(0)
	a.PrevHash = prev
	if a.Hash, err = artifactHash(a); err != nil {
		return Artifact{}, err
	}
	a.ID = artifactID(a.Hash)
	if err := s.write(ledger, newline, record{Artifact: &a}); err != nil {
		return Artifact{}, err
	}
	return clone(a), nil
}

// Deliver records that d.Artifacts went to d.ThreadID. Every artifact id must
// already be in the ledger.
func (s *Store) Deliver(ledger string, d Delivery) (Delivery, error) {
	if !idRe.MatchString(ledger) {
		return Delivery{}, badLedger(ledger)
	}
	if d.ThreadID == "" {
		return Delivery{}, errors.New("delivery needs a thread")
	}
	d = cloneDelivery(d)
	d.Ledger = ledger

	s.mu.Lock()
	defer s.mu.Unlock()
	entries, newline, err := s.entries(ledger)
	if err != nil {
		return Delivery{}, err
	}
	var (
		seq   int
		prev  string
		known = map[string]bool{}
	)
	for _, e := range entries {
		if e.err != nil {
			continue
		}
		seq, prev = e.rec.chainPos()
		if e.rec.Artifact != nil {
			known[e.rec.Artifact.ID] = true
		}
	}
	for _, id := range d.Artifacts {
		if !known[id] {
			return Delivery{}, fmt.Errorf("delivery names artifact %q, which is not in ledger %q", id, ledger)
		}
	}
	d.Seq = seq + 1
	d.CreatedAt = s.now().UTC().Round(0)
	d.PrevHash = prev
	if d.Hash, err = deliveryHash(d); err != nil {
		return Delivery{}, err
	}
	if err := s.write(ledger, newline, record{Delivery: &d}); err != nil {
		return Delivery{}, err
	}
	return cloneDelivery(d), nil
}

// Get returns the artifact with id from ledger.
func (s *Store) Get(ledger, id string) (Artifact, error) {
	if !idRe.MatchString(ledger) {
		return Artifact{}, badLedger(ledger)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	entries, _, err := s.entries(ledger)
	if err != nil {
		return Artifact{}, err
	}
	for _, e := range entries {
		if e.err == nil && e.rec.Artifact != nil && e.rec.Artifact.ID == id {
			return clone(*e.rec.Artifact), nil
		}
	}
	return Artifact{}, fmt.Errorf("artifact %q: %w", id, ErrNotFound)
}

// List returns every artifact and delivery in ledger, in chain order. A ledger
// that does not exist is empty. Lines that do not parse are skipped so the
// rest can still be read; Verify reports them.
func (s *Store) List(ledger string) (Ledger, error) {
	out := Ledger{ID: ledger}
	if !idRe.MatchString(ledger) {
		return out, badLedger(ledger)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	entries, _, err := s.entries(ledger)
	if err != nil {
		return out, err
	}
	for _, e := range entries {
		switch {
		case e.err != nil:
		case e.rec.Artifact != nil:
			out.Artifacts = append(out.Artifacts, clone(*e.rec.Artifact))
		default:
			out.Deliveries = append(out.Deliveries, cloneDelivery(*e.rec.Delivery))
		}
	}
	return out, nil
}

// LedgerOf returns the ledger that holds an artifact or delivery for threadID.
// When several do, it returns the one whose record for the thread is newest.
func (s *Store) LedgerOf(threadID string) (string, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	files, err := os.ReadDir(s.dir)
	if err != nil {
		return "", false
	}
	var (
		best   string
		bestAt time.Time
		found  bool
	)
	for _, f := range files {
		name := f.Name()
		ledger, ok := strings.CutSuffix(name, ".jsonl")
		if f.IsDir() || !ok || !idRe.MatchString(ledger) {
			continue
		}
		entries, _, err := s.entries(ledger)
		if err != nil {
			continue
		}
		for _, e := range entries {
			if e.err != nil {
				continue
			}
			if tid, at := e.rec.thread(); tid == threadID && (!found || at.After(bestAt)) {
				best, bestAt, found = ledger, at, true
			}
		}
	}
	return best, found
}

// Delivered returns the artifact ids of the latest delivery to threadID in
// ledger, or nil when there is none.
func (s *Store) Delivered(ledger, threadID string) ([]string, error) {
	if !idRe.MatchString(ledger) {
		return nil, badLedger(ledger)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	entries, _, err := s.entries(ledger)
	if err != nil {
		return nil, err
	}
	var ids []string
	for _, e := range entries {
		if e.err == nil && e.rec.Delivery != nil && e.rec.Delivery.ThreadID == threadID {
			ids = slices.Clone(e.rec.Delivery.Artifacts)
		}
	}
	return ids, nil
}

// Verify recomputes every hash, the chain and every seq in ledger, and reports
// the first problem. anchors maps artifact id to the hash it must have, so a
// truncated tail is caught: the anchored artifact is then missing.
func (s *Store) Verify(ledger string, anchors map[string]string) Report {
	if !idRe.MatchString(ledger) {
		return Report{Problem: badLedger(ledger).Error()}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	entries, _, err := s.entries(ledger)
	if err != nil {
		return Report{Problem: err.Error()}
	}
	var (
		seq   int
		prev  string
		found = map[string]string{} // artifact id -> hash, for anchors
	)
	bad := func(format string, args ...any) Report {
		return Report{Problem: fmt.Sprintf(format, args...), Head: prev, Records: seq}
	}
	for _, e := range entries {
		if e.err != nil {
			return bad("line %d: %v", e.line, e.err)
		}
		var (
			lg, pv, h string
			n         int
			want      string
		)
		if a := e.rec.Artifact; a != nil {
			lg, n, pv, h = a.Ledger, a.Seq, a.PrevHash, a.Hash
			want, err = artifactHash(*a)
		} else {
			d := e.rec.Delivery
			lg, n, pv, h = d.Ledger, d.Seq, d.PrevHash, d.Hash
			want, err = deliveryHash(*d)
		}
		switch {
		case err != nil:
			return bad("line %d: %v", e.line, err)
		case lg != ledger:
			return bad("line %d: record belongs to ledger %q", e.line, lg)
		case n != seq+1:
			return bad("line %d: seq %d, want %d (a record was removed or reordered)", e.line, n, seq+1)
		case pv != prev:
			return bad("line %d: previous hash does not match the record before it (a record was removed or reordered)", e.line)
		case want != h:
			return bad("line %d: hash does not match the record content (edited)", e.line)
		}
		if a := e.rec.Artifact; a != nil {
			if a.ID != artifactID(h) {
				return bad("line %d: id %q does not match its hash", e.line, a.ID)
			}
			found[a.ID] = h
		}
		seq, prev = n, h
	}
	for _, id := range slices.Sorted(maps.Keys(anchors)) {
		h, ok := found[id]
		switch {
		case !ok:
			return bad("anchor %s is missing (the ledger was truncated or the artifact removed)", id)
		case h != anchors[id]:
			return bad("anchor %s has hash %s, want %s", id, h, anchors[id])
		}
	}
	return Report{OK: true, Head: prev, Records: seq}
}

// entries parses dir/<ledger>.jsonl. A missing file is an empty ledger. The
// bool reports whether the file ends in a newline (or is empty), which decides
// whether an append must first end a torn last line. Callers hold s.mu.
func (s *Store) entries(ledger string) ([]entry, bool, error) {
	data, err := os.ReadFile(filepath.Join(s.dir, ledger+".jsonl"))
	if errors.Is(err, os.ErrNotExist) {
		return nil, true, nil
	}
	if err != nil {
		return nil, false, err
	}
	newline := len(data) == 0 || data[len(data)-1] == '\n'
	lines := bytes.Split(data, []byte("\n"))
	if newline {
		lines = lines[:len(lines)-1] // the empty piece after the final newline
	}
	out := make([]entry, 0, len(lines))
	for i, raw := range lines {
		e := entry{line: i + 1}
		if err := json.Unmarshal(raw, &e.rec); err != nil {
			e.err = fmt.Errorf("unparsable record (a torn write?): %w", err)
		} else if (e.rec.Artifact == nil) == (e.rec.Delivery == nil) {
			e.err = errors.New("record must hold exactly one of artifact or delivery")
		}
		out = append(out, e)
	}
	return out, newline, nil
}

// write appends one record as a line and syncs it. When the file ends in a torn
// line, the record starts on a fresh line so the torn one stays isolated.
func (s *Store) write(ledger string, newline bool, rec record) error {
	line, err := json.Marshal(rec)
	if err != nil {
		return err
	}
	if !newline {
		line = append([]byte("\n"), line...)
	}
	line = append(line, '\n')
	f, err := os.OpenFile(filepath.Join(s.dir, ledger+".jsonl"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	if _, err := f.Write(line); err != nil {
		f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

// artifactHash hashes the canonical JSON of a with Hash and ID cleared.
func artifactHash(a Artifact) (string, error) {
	a.ID, a.Hash = "", ""
	return digest(a)
}

// deliveryHash hashes the canonical JSON of d with Hash cleared.
func deliveryHash(d Delivery) (string, error) {
	d.Hash = ""
	return digest(d)
}

func digest(v any) (string, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return "", err
	}
	return sha256Bytes(b), nil
}

func artifactID(hash string) string {
	if len(hash) > 12 {
		hash = hash[:12]
	}
	return "art-" + hash
}

// sameContent reports whether two artifacts match once store-assigned fields
// and Inputs are ignored.
func sameContent(x, y Artifact) (bool, error) {
	strip := func(a Artifact) ([]byte, error) {
		a.ID, a.Ledger, a.Seq, a.Revision = "", "", 0, 0
		a.CreatedAt, a.PrevHash, a.Hash, a.Inputs = time.Time{}, "", "", nil
		return json.Marshal(a)
	}
	bx, err := strip(x)
	if err != nil {
		return false, err
	}
	by, err := strip(y)
	if err != nil {
		return false, err
	}
	return bytes.Equal(bx, by), nil
}

// capText cuts s to limit bytes at a rune boundary.
func capText(s string, limit int, truncated bool) (string, bool) {
	if len(s) <= limit {
		return s, truncated
	}
	n := limit
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n], true
}

func sha256Text(s string) string { return sha256Bytes([]byte(s)) }

func sha256Bytes(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func validKind(k Kind) bool {
	switch k {
	case KindTask, KindDesign, KindPlan, KindImplement, KindReview, KindCompare, KindDecision:
		return true
	}
	return false
}

func badLedger(id string) error {
	return fmt.Errorf("ledger %q: id must match %s", id, idRe)
}

// clone returns a with its slices, maps and Changes copied, so the caller and
// the store never share mutable state.
func clone(a Artifact) Artifact {
	a.Runtimes = slices.Clone(a.Runtimes)
	a.Inputs = slices.Clone(a.Inputs)
	a.Vars = maps.Clone(a.Vars)
	if a.Changes != nil {
		c := *a.Changes
		c.Files = slices.Clone(c.Files)
		a.Changes = &c
	}
	return a
}

func cloneDelivery(d Delivery) Delivery {
	d.Artifacts = slices.Clone(d.Artifacts)
	return d
}
