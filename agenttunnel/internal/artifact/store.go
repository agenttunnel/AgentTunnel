package artifact

import (
	"bytes"
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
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
	// ledgerCacheLimit bounds the parsed ledgers kept in memory: the least
	// recently used ledger is dropped once this many are in use and reloaded
	// from disk on demand.
	ledgerCacheLimit = 16
)

var (
	idRe   = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,63}$`)
	nodeRe = regexp.MustCompile(`^[a-z][a-z0-9-]*$`)
)

// Store keeps each ledger as dir/<ledger>.jsonl: one JSON record per line, with
// artifacts and deliveries in a single hash chain. Records are appended with
// O_APPEND and synced, so a crash can at worst leave a torn last line, which
// Verify reports and later appends work around.
//
// Each ledger is parsed and indexed once; later appends and reads use the
// in-memory index and only read bytes appended since the last sync. A thread to
// ledger index avoids scanning the directory on every lookup.
//
// Seq counts records across both kinds, starting at 1, so the chain has one
// position per line.
type Store struct {
	dir string
	now func() time.Time

	mu           sync.Mutex
	ledgers      map[string]*ledgerCache
	order        []string // cached ledger ids, least recently used first
	threads      map[string]threadRef
	projects     map[string][]projectRef
	projectSeen  map[string]struct{}
	threadsBuilt bool
}

type ledgerCache struct {
	id           string
	exists       bool
	size         int64 // bytes consumed from the file
	modTime      time.Time
	newline      bool // the consumed file ends in a newline
	entries      []entry
	seq          int
	prev         string
	known        map[string]*Artifact
	revisions    map[artifactKey]int
	latest       map[turnKey]*Artifact
	delivered    map[string][]string
	lastDelivery map[string]*Delivery
	verified     *Report
}

type artifactKey struct {
	node   string
	thread string
	kind   Kind
}

type turnKey struct {
	node   string
	thread string
	kind   Kind
	turn   int
}

type threadRef struct {
	ledger string
	at     time.Time
}

// projectRef locates one artifact linked to a project.
type projectRef struct {
	ledger string
	id     string
	at     time.Time
	seq    int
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
	return &Store{
		dir: dir, now: time.Now,
		ledgers:     map[string]*ledgerCache{},
		threads:     map[string]threadRef{},
		projects:    map[string][]projectRef{},
		projectSeen: map[string]struct{}{},
	}, nil
}

func newLedgerCache(id string) *ledgerCache {
	return &ledgerCache{
		id:           id,
		newline:      true,
		known:        map[string]*Artifact{},
		revisions:    map[artifactKey]int{},
		latest:       map[turnKey]*Artifact{},
		delivered:    map[string][]string{},
		lastDelivery: map[string]*Delivery{},
	}
}

// useLedger caches c for ledger and marks it most recently used, evicting the
// least recently used ledger past the limit.
func (s *Store) useLedger(ledger string, c *ledgerCache) {
	s.ledgers[ledger] = c
	if i := slices.Index(s.order, ledger); i >= 0 {
		s.order = slices.Delete(s.order, i, i+1)
	}
	s.order = append(s.order, ledger)
	for len(s.order) > ledgerCacheLimit {
		old := s.order[0]
		s.order = slices.Delete(s.order, 0, 1)
		delete(s.ledgers, old)
	}
}

// dropLedger forgets ledger's cached parse.
func (s *Store) dropLedger(ledger string) {
	delete(s.ledgers, ledger)
	if i := slices.Index(s.order, ledger); i >= 0 {
		s.order = slices.Delete(s.order, i, i+1)
	}
}

// Append adds a to ledger and returns the stored copy. Stage artifacts with
// the same node, thread and turn and the same content are idempotent: the
// newest matching record is returned and nothing is written. Tasks and
// decisions are always new records, since their inputs can differ across turns.
func (s *Store) Append(ledger string, a Artifact) (Artifact, error) {
	if !idRe.MatchString(ledger) {
		return Artifact{}, badLedger(ledger)
	}
	if !ValidNode(a.Node) {
		return Artifact{}, fmt.Errorf("artifact node %q is not allowed", a.Node)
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
		if c.Patch != "" && c.PatchSHA256 == "" {
			c.PatchSHA256 = sha256Text(c.Patch)
		}
		c.Patch, c.PatchTruncated = capText(c.Patch, maxPatch, c.PatchTruncated)
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	c, err := s.loadLedger(ledger)
	if err != nil {
		return Artifact{}, err
	}
	if idempotentAppend(a) {
		if newest := c.latest[turnKey{a.Node, a.ThreadID, a.Kind, a.Turn}]; newest != nil {
			same, err := sameContent(*newest, a)
			if err != nil {
				return Artifact{}, err
			}
			if same {
				return clone(*newest), nil
			}
		}
	}

	a.Seq = c.seq + 1
	a.Revision = c.revisions[artifactKey{a.Node, a.ThreadID, a.Kind}] + 1
	a.CreatedAt = s.now().UTC().Round(0)
	a.PrevHash = c.prev
	if a.Hash, err = artifactHash(a); err != nil {
		return Artifact{}, err
	}
	a.ID = artifactID(a.Hash)
	rec := record{Artifact: &a}
	n, err := s.write(ledger, c.newline, rec)
	if err != nil {
		return Artifact{}, err
	}
	s.addEntry(c, ledger, entry{line: len(c.entries) + 1, rec: rec})
	c.exists = true
	c.newline = true
	c.offsetAdd(n)
	s.finishWrite(c, ledger)
	return clone(a), nil
}

// idempotentAppend reports whether a repeated identical append should reuse the
// record already in the ledger. Only turn-bearing stage artifacts qualify: a
// task or decision has no turn of its own and repeated decisions are distinct.
func idempotentAppend(a Artifact) bool {
	if a.ThreadID == "" || a.Turn <= 0 {
		return false
	}
	switch a.Kind {
	case KindDesign, KindPlan, KindImplement, KindReview, KindCompare:
		return true
	}
	return false
}

func (c *ledgerCache) offsetAdd(n int) {
	c.size += int64(n)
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
	c, err := s.loadLedger(ledger)
	if err != nil {
		return Delivery{}, err
	}
	if latest := c.lastDelivery[d.ThreadID]; latest != nil && slices.Equal(latest.Artifacts, d.Artifacts) && latest.PromptSHA256 == d.PromptSHA256 {
		return cloneDelivery(*latest), nil
	}
	for _, id := range d.Artifacts {
		if c.known[id] == nil {
			return Delivery{}, fmt.Errorf("delivery names artifact %q, which is not in ledger %q", id, ledger)
		}
	}
	d.Seq = c.seq + 1
	d.CreatedAt = s.now().UTC().Round(0)
	d.PrevHash = c.prev
	if d.Hash, err = deliveryHash(d); err != nil {
		return Delivery{}, err
	}
	rec := record{Delivery: &d}
	n, err := s.write(ledger, c.newline, rec)
	if err != nil {
		return Delivery{}, err
	}
	s.addEntry(c, ledger, entry{line: len(c.entries) + 1, rec: rec})
	c.exists = true
	c.newline = true
	c.offsetAdd(n)
	s.finishWrite(c, ledger)
	return cloneDelivery(d), nil
}

// finishWrite records the file's modification time after an append so the next
// sync sees the append as its own change and does not reload the ledger. If
// the stat fails, the cache is dropped so the next call reloads from disk.
func (s *Store) finishWrite(c *ledgerCache, ledger string) {
	fi, err := os.Stat(filepath.Join(s.dir, ledger+".jsonl"))
	if err != nil {
		s.dropLedger(ledger)
		return
	}
	c.modTime = fi.ModTime()
}

// Head returns the hash of the ledger's latest record, or "" when the ledger
// is unknown or empty.
func (s *Store) Head(ledger string) (string, error) {
	if !idRe.MatchString(ledger) {
		return "", badLedger(ledger)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	c, err := s.loadLedger(ledger)
	if err != nil {
		return "", err
	}
	return c.prev, nil
}

// Get returns the artifact with id from ledger.
func (s *Store) Get(ledger, id string) (Artifact, error) {
	if !idRe.MatchString(ledger) {
		return Artifact{}, badLedger(ledger)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	c, err := s.loadLedger(ledger)
	if err != nil {
		return Artifact{}, err
	}
	if a := c.known[id]; a != nil {
		return clone(*a), nil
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
	c, err := s.loadLedger(ledger)
	if err != nil {
		return out, err
	}
	s.collect(c, &out)
	return out, nil
}

func (s *Store) collect(c *ledgerCache, out *Ledger) {
	for _, e := range c.entries {
		switch {
		case e.err != nil:
		case e.rec.Artifact != nil:
			out.Artifacts = append(out.Artifacts, clone(*e.rec.Artifact))
		default:
			out.Deliveries = append(out.Deliveries, cloneDelivery(*e.rec.Delivery))
		}
	}
}

// Audit reads a ledger and verifies it from the same parsed entries, in one
// pass over a fresh read of the file.
func (s *Store) Audit(ledger string, anchors map[string]string) (Ledger, Report, error) {
	out := Ledger{ID: ledger}
	if !idRe.MatchString(ledger) {
		return out, Report{}, badLedger(ledger)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	c, err := s.loadLedgerFresh(ledger)
	if err != nil {
		return out, Report{}, err
	}
	s.collect(c, &out)
	return out, s.verifyLedger(c, ledger, anchors), nil
}

// LedgerOf returns the ledger that holds an artifact or delivery for threadID.
// When several do, it returns the one whose record for the thread is newest.
func (s *Store) LedgerOf(threadID string) (string, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.threadsBuilt {
		s.scanThreads()
	}
	ref, ok := s.threads[threadID]
	if !ok {
		return "", false
	}
	return ref.ledger, true
}

// ProjectArtifacts returns the newest artifacts linked to projectID, up to
// limit, oldest first so a briefing reads in the order the work was made. An
// unknown project lists nothing.
func (s *Store) ProjectArtifacts(projectID string, limit int) ([]Artifact, error) {
	if projectID == "" || limit <= 0 {
		return nil, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.threadsBuilt {
		s.scanThreads()
	}
	refs := slices.Clone(s.projects[projectID])
	slices.SortFunc(refs, func(a, b projectRef) int {
		if c := b.at.Compare(a.at); c != 0 {
			return c
		}
		if c := cmp.Compare(b.seq, a.seq); c != 0 {
			return c
		}
		return cmp.Compare(b.ledger, a.ledger)
	})
	if len(refs) > limit {
		refs = refs[:limit]
	}
	// The most recent refs are not ordered by ledger, so read each ledger at most
	// once and pick the artifacts by id.
	byLedger := map[string]map[string]Artifact{}
	out := make([]Artifact, 0, len(refs))
	for _, ref := range refs {
		arts, ok := byLedger[ref.ledger]
		if !ok {
			c, err := s.loadLedger(ref.ledger)
			if err != nil {
				return nil, err
			}
			arts = map[string]Artifact{}
			for id, a := range c.known {
				arts[id] = *a
			}
			byLedger[ref.ledger] = arts
		}
		if a, ok := arts[ref.id]; ok {
			out = append(out, clone(a))
		}
	}
	slices.SortFunc(out, func(a, b Artifact) int {
		if c := a.CreatedAt.Compare(b.CreatedAt); c != 0 {
			return c
		}
		if c := cmp.Compare(a.Seq, b.Seq); c != 0 {
			return c
		}
		return cmp.Compare(a.Ledger, b.Ledger)
	})
	return out, nil
}

// scanThreads builds the thread and project indexes once from the ledgers
// already on disk. Later writes update the indexes directly.
func (s *Store) scanThreads() {
	s.threadsBuilt = true
	files, err := os.ReadDir(s.dir)
	if err != nil {
		return
	}
	for _, f := range files {
		name := f.Name()
		ledger, ok := strings.CutSuffix(name, ".jsonl")
		if f.IsDir() || !ok || !idRe.MatchString(ledger) {
			continue
		}
		_, _ = s.loadLedger(ledger)
	}
}

func (s *Store) noteThread(ledger, tid string, at time.Time) {
	if tid == "" {
		return
	}
	if s.threads == nil {
		s.threads = map[string]threadRef{}
	}
	best, ok := s.threads[tid]
	if !ok || at.After(best.at) {
		s.threads[tid] = threadRef{ledger: ledger, at: at}
	}
}

func (s *Store) noteProject(ledger string, a *Artifact) {
	if a == nil || a.ProjectID == "" || a.ID == "" {
		return
	}
	if s.projects == nil {
		s.projects = map[string][]projectRef{}
	}
	if s.projectSeen == nil {
		s.projectSeen = map[string]struct{}{}
	}
	// Re-reading an evicted ledger must not duplicate its entries in the index.
	if _, seen := s.projectSeen[a.ID]; seen {
		return
	}
	s.projectSeen[a.ID] = struct{}{}
	s.projects[a.ProjectID] = append(s.projects[a.ProjectID], projectRef{ledger: ledger, id: a.ID, at: a.CreatedAt, seq: a.Seq})
}

// Delivered returns the artifact ids of the latest delivery to threadID in
// ledger, or nil when there is none.
func (s *Store) Delivered(ledger, threadID string) ([]string, error) {
	if !idRe.MatchString(ledger) {
		return nil, badLedger(ledger)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	c, err := s.loadLedger(ledger)
	if err != nil {
		return nil, err
	}
	ids, ok := c.delivered[threadID]
	if !ok {
		return nil, nil
	}
	return slices.Clone(ids), nil
}

// Verify recomputes every hash, the chain and every seq in ledger, and reports
// the first problem. anchors maps artifact id to the hash it must have, so a
// truncated tail is caught: the anchored artifact is then missing. It reads the
// file fresh, since a same-size edit can share the cached file's timestamp.
func (s *Store) Verify(ledger string, anchors map[string]string) Report {
	if !idRe.MatchString(ledger) {
		return Report{Problem: badLedger(ledger).Error()}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	c, err := s.loadLedgerFresh(ledger)
	if err != nil {
		return Report{Problem: err.Error()}
	}
	return s.verifyLedger(c, ledger, anchors)
}

func (s *Store) verifyLedger(c *ledgerCache, ledger string, anchors map[string]string) Report {
	base := s.verifyBase(c, ledger)
	if !base.OK {
		return base
	}
	for _, id := range slices.Sorted(maps.Keys(anchors)) {
		a, ok := c.known[id]
		switch {
		case !ok:
			return Report{Problem: fmt.Sprintf("anchor %s is missing (the ledger was truncated or the artifact removed)", id), Head: base.Head, Records: base.Records, Warning: base.Warning}
		case a.Hash != anchors[id]:
			return Report{Problem: fmt.Sprintf("anchor %s has hash %s, want %s", id, a.Hash, anchors[id]), Head: base.Head, Records: base.Records, Warning: base.Warning}
		}
	}
	return base
}

func (s *Store) verifyBase(c *ledgerCache, ledger string) Report {
	if c.verified != nil {
		return *c.verified
	}
	var (
		seq     int
		prev    string
		warning string
	)
	bad := func(format string, args ...any) Report {
		rep := Report{Problem: fmt.Sprintf(format, args...), Head: prev, Records: seq, Warning: warning}
		c.verified = &rep
		return rep
	}
	for _, e := range c.entries {
		if e.err != nil {
			if warning == "" {
				warning = fmt.Sprintf("line %d: %v", e.line, e.err)
			}
			continue
		}
		var (
			lg, pv, h string
			n         int
			want      string
			err       error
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
		}
		seq, prev = n, h
	}
	rep := Report{OK: true, Head: prev, Records: seq, Warning: warning}
	c.verified = &rep
	return rep
}

// loadLedgerFresh re-reads ledger from disk, replacing the cached parse. An
// integrity check must see the bytes on disk even when an edit kept the file's
// size and the filesystem's timestamp granularity hides the change. Callers
// hold s.mu.
func (s *Store) loadLedgerFresh(ledger string) (*ledgerCache, error) {
	if s.ledgers == nil {
		s.ledgers = map[string]*ledgerCache{}
	}
	path := filepath.Join(s.dir, ledger+".jsonl")
	fi, err := os.Stat(path)
	if errors.Is(err, os.ErrNotExist) {
		c := newLedgerCache(ledger)
		s.useLedger(ledger, c)
		return c, nil
	}
	if err != nil {
		return nil, err
	}
	c, err := s.loadLedgerFull(ledger, path, fi)
	if err != nil {
		return nil, err
	}
	s.useLedger(ledger, c)
	return c, nil
}

// loadLedger brings ledger's cache in line with the file, reading only bytes
// appended since the last load when possible. Callers hold s.mu.
func (s *Store) loadLedger(ledger string) (*ledgerCache, error) {
	if s.ledgers == nil {
		s.ledgers = map[string]*ledgerCache{}
	}
	path := filepath.Join(s.dir, ledger+".jsonl")
	fi, err := os.Stat(path)
	if errors.Is(err, os.ErrNotExist) {
		c := newLedgerCache(ledger)
		s.useLedger(ledger, c)
		return c, nil
	}
	if err != nil {
		return nil, err
	}
	c := s.ledgers[ledger]
	if c != nil && c.exists && fi.Size() == c.size && fi.ModTime().Equal(c.modTime) {
		s.useLedger(ledger, c)
		return c, nil
	}
	var loaded *ledgerCache
	if c != nil && c.exists && c.newline && fi.Size() > c.size {
		loaded, err = s.loadLedgerTail(ledger, c, path, fi)
	} else {
		loaded, err = s.loadLedgerFull(ledger, path, fi)
	}
	if err != nil {
		return nil, err
	}
	s.useLedger(ledger, loaded)
	return loaded, nil
}

func (s *Store) loadLedgerTail(ledger string, c *ledgerCache, path string, fi os.FileInfo) (*ledgerCache, error) {
	f, err := os.Open(path)
	if err != nil {
		return s.loadLedgerFull(ledger, path, fi)
	}
	if _, err := f.Seek(c.size, io.SeekStart); err != nil {
		f.Close()
		return s.loadLedgerFull(ledger, path, fi)
	}
	tail, err := io.ReadAll(f)
	f.Close()
	if err != nil {
		return s.loadLedgerFull(ledger, path, fi)
	}
	newline := len(tail) == 0 || tail[len(tail)-1] == '\n'
	entries := parseEntries(tail, len(c.entries)+1, newline)
	for _, e := range entries {
		if e.err != nil {
			// A line before the consumed offset changed and the file grew; the
			// bytes read as a tail are not appended records. Re-read the file.
			return s.loadLedgerFull(ledger, path, fi)
		}
	}
	s.addEntries(c, ledger, entries)
	c.size += int64(len(tail))
	c.newline = newline
	if nfi, err := os.Stat(path); err == nil {
		c.modTime = nfi.ModTime()
	}
	return c, nil
}

func (s *Store) loadLedgerFull(ledger, path string, fi os.FileInfo) (*ledgerCache, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return newLedgerCache(ledger), nil
	}
	if err != nil {
		return nil, err
	}
	newline := len(data) == 0 || data[len(data)-1] == '\n'
	c := newLedgerCache(ledger)
	c.exists = true
	c.size = int64(len(data))
	c.modTime = fi.ModTime()
	c.newline = newline
	s.addEntries(c, ledger, parseEntries(data, 1, newline))
	return c, nil
}

func (s *Store) addEntries(c *ledgerCache, ledger string, entries []entry) {
	for _, e := range entries {
		s.addEntry(c, ledger, e)
	}
}

// addEntry appends one parsed record to the cache and its indexes.
func (s *Store) addEntry(c *ledgerCache, ledger string, e entry) {
	c.entries = append(c.entries, e)
	c.verified = nil
	if e.err != nil {
		return
	}
	if a := e.rec.Artifact; a != nil {
		c.seq, c.prev = a.Seq, a.Hash
		c.known[a.ID] = a
		c.revisions[artifactKey{a.Node, a.ThreadID, a.Kind}]++
		c.latest[turnKey{a.Node, a.ThreadID, a.Kind, a.Turn}] = a
		s.noteThread(ledger, a.ThreadID, a.CreatedAt)
		s.noteProject(ledger, a)
		return
	}
	if d := e.rec.Delivery; d != nil {
		c.seq, c.prev = d.Seq, d.Hash
		c.delivered[d.ThreadID] = slices.Clone(d.Artifacts)
		c.lastDelivery[d.ThreadID] = d
		s.noteThread(ledger, d.ThreadID, d.CreatedAt)
	}
}

// parseEntries parses raw lines starting at startLine. When newline is false,
// the final incomplete line is still an entry (a torn write) and stays
// reported.
func parseEntries(raw []byte, startLine int, newline bool) []entry {
	if len(raw) == 0 {
		return nil
	}
	lines := bytes.Split(raw, []byte("\n"))
	if newline {
		lines = lines[:len(lines)-1]
	}
	out := make([]entry, 0, len(lines))
	for i, b := range lines {
		e := entry{line: startLine + i}
		e.rec, e.err = parseRecord(b)
		out = append(out, e)
	}
	return out
}

// parseRecord reads one ledger line. Unknown fields are refused, and so is data
// after the record, so a line holds exactly what the hash covers.
func parseRecord(raw []byte) (record, error) {
	var rec record
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&rec); err != nil {
		return record{}, fmt.Errorf("unparsable record (a torn write?): %w", err)
	}
	if _, err := dec.Token(); err != io.EOF {
		return record{}, errors.New("unparsable record (a torn write?): data after the record")
	}
	if (rec.Artifact == nil) == (rec.Delivery == nil) {
		return record{}, errors.New("record must hold exactly one of artifact or delivery")
	}
	return rec, nil
}

// write appends one record as a line and syncs it. When the file ends in a torn
// line, the record starts on a fresh line so the torn one stays isolated. It
// returns the number of bytes written.
func (s *Store) write(ledger string, newline bool, rec record) (int, error) {
	line, err := json.Marshal(rec)
	if err != nil {
		return 0, err
	}
	if !newline {
		line = append([]byte("\n"), line...)
	}
	line = append(line, '\n')
	f, err := os.OpenFile(filepath.Join(s.dir, ledger+".jsonl"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return 0, err
	}
	if _, err := f.Write(line); err != nil {
		f.Close()
		return 0, err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return 0, err
	}
	return len(line), f.Close()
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

// ValidNode reports whether node is an allowed artifact node name: empty for
// pipeline artifacts, or a workflow-style lowercase key.
func ValidNode(node string) bool { return node == "" || nodeRe.MatchString(node) }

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
