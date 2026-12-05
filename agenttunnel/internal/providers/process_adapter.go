package providers

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"

	"github.com/agenttunnel/agenttunnel-go/internal/contracts"
)

// ProcessAdapter runs a provider CLI as a child process and translates its
// stdout/stderr lines into normalized Events. Every CLI-shaped harness uses it.
type ProcessAdapter struct {
	driver Driver

	mu       sync.Mutex
	cmd      *exec.Cmd
	stdin    io.WriteCloser
	events   chan Event
	stop     chan struct{}
	waitDone chan struct{}
	waitErr  error
	closed   bool

	// killTree signals the child's whole process group. A field so a test can
	// model a signal that misses a grandchild still forking.
	killTree func(*exec.Cmd)
	// kill is closed by Stop, asking the reaper to sweep the group.
	kill     chan struct{}
	killOnce sync.Once

	// maxLine caps one stdout/stderr line; a field so a test can use a small cap.
	maxLine int
}

// The reaper re-signals a stopped child's process group until its pipes close.
// It starts at reapInterval and doubles up to reapIntervalMax, and gives up
// after reapBudget: a grandchild that left the group (setsid) keeps the pipe
// open with no process left to signal, so an unbounded sweep would only spin.
const (
	reapInterval    = 10 * time.Millisecond
	reapIntervalMax = 250 * time.Millisecond
	reapBudget      = 10 * time.Second

	maxLineBytes = 8 * 1024 * 1024
)

// NewProcessAdapter builds an adapter for a driver.
func NewProcessAdapter(driver Driver) *ProcessAdapter {
	return &ProcessAdapter{
		driver:   driver,
		events:   make(chan Event, 256),
		stop:     make(chan struct{}),
		waitDone: make(chan struct{}),
		killTree: killProcessGroup,
		kill:     make(chan struct{}),
		maxLine:  maxLineBytes,
	}
}

func (p *ProcessAdapter) Harness() contracts.Harness { return p.driver.Harness() }

// Start launches the harness process and begins streaming. It returns once the
// process is started; the events channel closes when the process exits.
func (p *ProcessAdapter) Start(ctx context.Context, spec SessionSpec) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.cmd != nil {
		return errors.New("adapter already started")
	}

	inv, tr, err := p.driver.BuildInvocation(spec)
	if err != nil {
		return err
	}
	// The invocation's files outlive a failed start only if nothing removes
	// them, so release them on every early return. Once the goroutines below
	// own the run, the wait goroutine releases them after the child exits.
	launched := false
	defer func() {
		if !launched && inv.Cleanup != nil {
			inv.Cleanup()
		}
	}()
	cmd := exec.CommandContext(ctx, inv.Binary, inv.Args...)
	setProcessGroup(cmd)
	// Context cancellation must reap the whole process group, or an orphaned
	// grandchild keeps the stdout pipe open and blocks streaming forever.
	cmd.Cancel = func() error { p.killTree(cmd); return nil }
	if spec.Workdir != "" {
		cmd.Dir = spec.Workdir
	}
	if env := append(append([]string{}, spec.Env...), inv.Env...); len(env) > 0 {
		cmd.Env = append(os.Environ(), env...)
	}

	// Only open a stdin pipe when the prompt is delivered that way, or when
	// the invocation carries stdin JSON frames (claude's image input). When
	// neither applies, stdin is left closed (the child gets /dev/null):
	// several harness CLIs read stdin whenever it is not a TTY and would
	// otherwise block forever waiting for EOF.
	var stdin io.WriteCloser
	if inv.PromptVia == "stdin" || len(inv.StdinJSONFrames) > 0 {
		stdin, err = cmd.StdinPipe()
		if err != nil {
			return err
		}
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	p.cmd = cmd
	p.stdin = stdin
	// The child is live from here, so an early return must stop and reap it
	// before the deferred Cleanup removes files it may still be reading.
	abort := func(err error) error {
		p.killTree(cmd)
		_ = cmd.Wait()
		return err
	}

	switch {
	case len(inv.StdinJSONFrames) > 0:
		// Frames are written and closed right away: a stream-json child
		// answers the whole message at EOF, and Send has nothing to add.
		for _, f := range inv.StdinJSONFrames {
			if _, err := io.WriteString(stdin, f); err != nil {
				return abort(err)
			}
			if _, err := io.WriteString(stdin, "\n"); err != nil {
				return abort(err)
			}
		}
		if err := stdin.Close(); err != nil {
			return abort(err)
		}
		p.stdin = nil
	case inv.PromptVia == "stdin" && stdin != nil && spec.Prompt != "":
		_, _ = io.WriteString(stdin, spec.Prompt)
		if !strings.HasSuffix(spec.Prompt, "\n") {
			_, _ = io.WriteString(stdin, "\n")
		}
	}

	var wg sync.WaitGroup
	wg.Add(2)
	// A line over the cap stops its pump; the run then fails with that error
	// instead of reading as a truncated success.
	var pumpErr error
	var pumpErrOnce sync.Once
	pumpFailed := func(err error) {
		pumpErrOnce.Do(func() {
			pumpErr = err
			p.emit(Event{Kind: contracts.LogError, Text: err.Error()})
			p.killTree(cmd)
		})
	}
	go func() {
		defer wg.Done()
		if err := p.pump(stdout, tr, false); err != nil {
			pumpFailed(err)
		}
	}()
	go func() {
		defer wg.Done()
		if err := p.pump(stderr, tr, true); err != nil {
			pumpFailed(err)
		}
	}()
	drained := make(chan struct{})
	go func() { wg.Wait(); close(drained) }()
	go p.reap(ctx, cmd, drained)

	go func() {
		<-drained // drain pipes fully before reaping
		err := cmd.Wait()
		if pumpErr != nil {
			err = pumpErr
		} else if err != nil {
			p.emit(Event{Kind: contracts.LogError, Text: err.Error()})
		}
		if inv.Cleanup != nil {
			inv.Cleanup()
		}
		p.finish(err)
	}()
	launched = true
	return nil
}

// reap keeps a stopped child's process group signalled until its pipes close.
// One signal can miss a grandchild that is still forking when it lands; that
// grandchild is then reparented and holds the stdout pipe open, so the drain
// (and with it the turn's unwind) would wait for it to exit on its own. The
// leader stays unreaped until drained, so its pgid cannot be reused meanwhile.
func (p *ProcessAdapter) reap(ctx context.Context, cmd *exec.Cmd, drained <-chan struct{}) {
	select {
	case <-drained:
		return
	case <-ctx.Done():
	case <-p.kill:
	}
	deadline := time.Now().Add(reapBudget)
	gap := reapInterval
	for {
		// Check drained before each signal, so a sweep that starts after the
		// pipes closed (and possibly after cmd.Wait reaped the leader) stops.
		select {
		case <-drained:
			return
		default:
		}
		p.killTree(cmd)
		if time.Now().After(deadline) {
			return
		}
		t := time.NewTimer(gap)
		select {
		case <-drained:
			t.Stop()
			return
		case <-t.C:
		}
		gap = min(gap*2, reapIntervalMax)
	}
}

// Stream returns the normalized event channel for the running session.
func (p *ProcessAdapter) Stream(_ context.Context) (<-chan Event, error) {
	p.mu.Lock()
	started := p.cmd != nil
	p.mu.Unlock()
	if !started {
		return nil, errors.New("adapter not started")
	}
	return p.events, nil
}

// Send writes a follow-up message to the harness's stdin.
func (p *ProcessAdapter) Send(_ context.Context, message string) error {
	p.mu.Lock()
	stdin := p.stdin
	p.mu.Unlock()
	if stdin == nil {
		return errors.New("stdin is closed")
	}
	_, err := io.WriteString(stdin, message+"\n")
	return err
}

// Interrupt asks the harness to stop the current turn.
func (p *ProcessAdapter) Interrupt(_ context.Context) error {
	p.mu.Lock()
	cmd := p.cmd
	p.mu.Unlock()
	if cmd == nil || cmd.Process == nil {
		return errors.New("process is not running")
	}
	return cmd.Process.Signal(os.Interrupt)
}

// Stop terminates the harness process.
func (p *ProcessAdapter) Stop(_ context.Context) error {
	p.mu.Lock()
	cmd := p.cmd
	p.stdin = nil
	p.mu.Unlock()
	if cmd == nil || cmd.Process == nil {
		return nil
	}
	p.killOnce.Do(func() { close(p.kill) })
	p.killTree(cmd)
	return nil
}

// Wait blocks until the process has exited and returns its exit error.
func (p *ProcessAdapter) Wait(ctx context.Context) error {
	select {
	case <-p.waitDone:
		p.mu.Lock()
		defer p.mu.Unlock()
		return p.waitErr
	case <-ctx.Done():
		return ctx.Err()
	}
}

// pump streams one pipe. stderr marks the events it emits, so a run can tell
// the child's diagnostics from its stdout.
func (p *ProcessAdapter) pump(r io.Reader, tr Translator, stderr bool) error {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 64*1024), p.maxLine)
	for sc.Scan() {
		line := sc.Text()
		if tr == nil {
			kind := contracts.LogText
			if stderr {
				kind = contracts.LogRaw
			}
			p.emit(Event{Kind: kind, Text: line, Stderr: stderr})
			continue
		}
		for _, ev := range tr.Translate(line) {
			ev.Stderr = stderr
			p.emit(ev)
		}
	}
	if err := sc.Err(); err != nil {
		return fmt.Errorf("harness output unreadable: %w", err)
	}
	return nil
}

func (p *ProcessAdapter) emit(ev Event) {
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return
	}
	ch := p.events
	p.mu.Unlock()
	select {
	case ch <- ev:
	case <-p.stop:
	}
}

func (p *ProcessAdapter) finish(err error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return
	}
	p.closed = true
	p.waitErr = err
	close(p.stop)
	close(p.events)
	close(p.waitDone)
}
