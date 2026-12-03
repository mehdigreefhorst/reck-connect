package pty

import "time"

// TurnOrigin says who submitted a pane's last prompt: the user typing in
// the pane, or the orchestrator through chats.Send.
type TurnOrigin int

const (
	// OriginNone: nothing has been submitted since the pane started.
	OriginNone TurnOrigin = iota
	// OriginUser: the user submitted the last prompt.
	OriginUser
	// OriginOrchestrator: the orchestrator submitted the last prompt.
	OriginOrchestrator
)

func (o TurnOrigin) String() string {
	switch o {
	case OriginUser:
		return "user"
	case OriginOrchestrator:
		return "orchestrator"
	}
	return "none"
}

// turnOriginState is guarded by Pane.mu.
type turnOriginState struct {
	origin TurnOrigin
	at     time.Time
	// queuedSubmit: the orchestrator's prompt is still in the wake queue
	// of a sleeping pane. Its delivery is the orchestrator's submit, not
	// the user's.
	queuedSubmit bool
}

// noteSubmitLocked records a submitted prompt. Caller holds p.mu.
func (p *Pane) noteSubmitLocked(now time.Time) {
	if p.turn.queuedSubmit {
		p.turn.queuedSubmit = false
		p.turn.origin, p.turn.at = OriginOrchestrator, now
		return
	}
	p.turn.origin, p.turn.at = OriginUser, now
}

// TurnOrigin reports who submitted the last prompt and when.
func (p *Pane) TurnOrigin() (TurnOrigin, time.Time) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.turn.origin, p.turn.at
}

// MarkOrchestratorTurn records that the orchestrator has just submitted a
// prompt (called by chats.Send after its Enter). When the pane is waking
// and the prompt is still queued, the submit the queue later delivers is
// counted as the orchestrator's too.
func (p *Pane) MarkOrchestratorTurn(at time.Time) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.turn.origin, p.turn.at = OriginOrchestrator, at
	p.turn.queuedSubmit = p.wake.inFlight && len(p.wake.queue) > 0
}
