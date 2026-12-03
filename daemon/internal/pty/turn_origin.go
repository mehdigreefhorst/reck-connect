package pty

import (
	"time"

	"github.com/rudie-verweij/reck-connect/proto"
)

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
	// turns are the prompts submitted and not yet ended by a Stop, oldest
	// first. Claude Code queues text typed during a turn and runs it as
	// the next turn, so a Stop ends the oldest one.
	turns []submittedTurn
}

type submittedTurn struct {
	origin TurnOrigin
	at     time.Time
}

// maxOpenTurns bounds the open-turn list against Stops that never come.
const maxOpenTurns = 8

// noteSubmitLocked records a submitted prompt. Caller holds p.mu.
func (p *Pane) noteSubmitLocked(now time.Time) {
	origin := OriginUser
	if p.turn.queuedSubmit {
		p.turn.queuedSubmit = false
		origin = OriginOrchestrator
	}
	p.turn.origin, p.turn.at = origin, now
	// With no turn running, earlier open turns ended without a Stop (an
	// interrupt, a crash): forget them so they do not shift later Stops.
	if p.agentState != proto.AgentStateWorking && p.agentState != proto.AgentStateAttention {
		p.turn.turns = p.turn.turns[:0]
	}
	if len(p.turn.turns) == maxOpenTurns {
		p.turn.turns = append(p.turn.turns[:0], p.turn.turns[1:]...)
	}
	p.turn.turns = append(p.turn.turns, submittedTurn{origin, now})
}

// EndTurn records that a turn ended (a Stop) and returns whose it was:
// the oldest open turn. next is true when another submitted prompt is
// already waiting to run. With no open turn it returns the last origin.
func (p *Pane) EndTurn() (origin TurnOrigin, at time.Time, next bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.turn.turns) == 0 {
		return p.turn.origin, p.turn.at, false
	}
	head := p.turn.turns[0]
	p.turn.turns = append(p.turn.turns[:0], p.turn.turns[1:]...)
	return head.origin, head.at, len(p.turn.turns) > 0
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
	if p.turn.queuedSubmit {
		return // the submit is noted when the queue is delivered
	}
	// The Enter chats.Send just typed was noted as a submit; it is ours.
	if n := len(p.turn.turns); n > 0 {
		p.turn.turns[n-1] = submittedTurn{OriginOrchestrator, at}
	} else {
		p.turn.turns = append(p.turn.turns, submittedTurn{OriginOrchestrator, at})
	}
}

// RunningTurn is whose turn is running now: the oldest open turn, or the
// last origin when none is open.
func (p *Pane) RunningTurn() (TurnOrigin, time.Time) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.turn.turns) > 0 {
		return p.turn.turns[0].origin, p.turn.turns[0].at
	}
	return p.turn.origin, p.turn.at
}
