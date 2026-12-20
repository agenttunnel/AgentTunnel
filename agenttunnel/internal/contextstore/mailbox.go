package contextstore

import (
	"errors"
	"sync"

	"github.com/agenttunnel/agenttunnel-go/internal/contracts"
)

// ErrMailboxDisabled is returned when posting while peer messaging is off.
var ErrMailboxDisabled = errors.New("peer mailbox is disabled")

// Mailbox is an opt-in peer-to-peer message bus between a thread's agents. It is
// disabled by default: every Post is rejected until SetEnabled(true).
//
// The enabled flag is not authoritative: production always enables the runtime
// box and gates on the durable ThreadState.PeerMailbox flag instead, so a
// restart cannot desync delivery from what the event log recorded. The flag
// remains so tests can exercise the error path.
type Mailbox struct {
	mu      sync.RWMutex
	enabled bool
	inboxes map[inboxKey][]contracts.MailboxPosted
	// read is how many messages of each inbox an agent has already read via
	// the mid-run inbox tool. A read advances the cursor so a polling agent
	// sees only what is new; the messages themselves stay until Drain, so a
	// run that never polls still receives them at its next prompt.
	read map[inboxKey]int
}

// inboxKey partitions a runtime inbox by thread and agent. Agent ids repeat
// across threads — every thread's lead is the fixed agent-orchestrator — so
// keying by agent alone would let one thread's pass drain another thread's
// messages when turns run concurrently.
type inboxKey struct {
	thread contracts.ThreadID
	agent  contracts.AgentID
}

// NewMailbox returns a disabled mailbox.
func NewMailbox() *Mailbox {
	return &Mailbox{
		inboxes: map[inboxKey][]contracts.MailboxPosted{},
		read:    map[inboxKey]int{},
	}
}

// SetEnabled turns peer messaging on or off.
func (m *Mailbox) SetEnabled(v bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.enabled = v
}

// Enabled reports whether peer messaging is on.
func (m *Mailbox) Enabled() bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.enabled
}

// Post delivers a message to its recipient within the sender's thread, or
// fails if the mailbox is disabled.
func (m *Mailbox) Post(thread contracts.ThreadID, msg contracts.MailboxPosted) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.enabled {
		return ErrMailboxDisabled
	}
	m.inboxes[inboxKey{thread: thread, agent: msg.To}] = append(m.inboxes[inboxKey{thread: thread, agent: msg.To}], msg)
	return nil
}

// Inbox returns the messages addressed to an agent in a thread.
func (m *Mailbox) Inbox(thread contracts.ThreadID, agent contracts.AgentID) []contracts.MailboxPosted {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return append([]contracts.MailboxPosted(nil), m.inboxes[inboxKey{thread: thread, agent: agent}]...)
}

// ReadInbox returns the messages an agent has not yet read via the mid-run
// inbox tool and advances its read cursor past them, so a polling agent sees
// only what is new. The messages themselves stay in the inbox until Drain —
// a read is not a delivery. What was already read mid-run is not redelivered
// at the next prompt: Drain returns only the unread tail.
func (m *Mailbox) ReadInbox(thread contracts.ThreadID, agent contracts.AgentID) []contracts.MailboxPosted {
	m.mu.Lock()
	defer m.mu.Unlock()
	key := inboxKey{thread: thread, agent: agent}
	msgs := m.inboxes[key]
	seen := m.read[key]
	if seen > len(msgs) {
		seen = len(msgs)
	}
	m.read[key] = len(msgs)
	return append([]contracts.MailboxPosted(nil), msgs[seen:]...)
}

// Drain returns the messages addressed to an agent in a thread that it has
// not already read via the mid-run inbox tool, and clears that inbox, so a
// prompt never re-delivers what a previous pass already saw — neither what
// was drained nor what was read mid-run.
func (m *Mailbox) Drain(thread contracts.ThreadID, agent contracts.AgentID) []contracts.MailboxPosted {
	m.mu.Lock()
	defer m.mu.Unlock()
	key := inboxKey{thread: thread, agent: agent}
	msgs := m.inboxes[key]
	seen := m.read[key]
	if seen > len(msgs) {
		seen = len(msgs)
	}
	delete(m.inboxes, key)
	delete(m.read, key)
	return append([]contracts.MailboxPosted(nil), msgs[seen:]...)
}
