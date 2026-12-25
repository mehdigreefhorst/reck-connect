package pty

import (
	"sync"
	"time"
)

// InputLock is held by a writer for the whole of one paste-and-submit, so
// two writers (a send, a report batch, an inbox delivery) never interleave
// their text in one pane, and one writer's turn is not taken as proof
// for another's.
func (p *Pane) InputLock() sync.Locker { return &p.inputMu }

// MarkUnsubmitted records that text is sitting unsubmitted in the input
// box as of at. A writer whose Enter the agent ignored calls it, because
// the pane cleared its own record when that Enter went through the
// terminal; without it the next writer would append to the stuck text.
func (p *Pane) MarkUnsubmitted(at time.Time) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.unsubmitted, p.unsubmittedAt, p.draftAt = true, at, at
	if _, onHolder := p.backend.(*holderBackend); onHolder {
		go p.pushHolderMeta()
	}
}

// Waking reports whether the pane is between agents: going to sleep, or
// waking up. Input written now is queued for the next agent, so a writer
// that needs to see its text submitted must wait this out.
func (p *Pane) Waking() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.hibernating || p.wake.inFlight
}

// EventsSeen counts the agent events the pane has recorded so far.
func (p *Pane) EventsSeen() uint64 {
	if p.eventLog == nil {
		return 0
	}
	return p.eventLog.Total()
}
