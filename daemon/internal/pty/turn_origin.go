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
	// orch is the orchestrator that submitted the last prompt, zero for
	// the user's.
	orch Sender
	// queuedSubmit: the orchestrator's prompt is still in the wake queue
	// of a sleeping pane. Its delivery is the orchestrator's submit, not
	// the user's. queuedOrch is which orchestrator it was.
	queuedSubmit bool
	queuedOrch   Sender
	// lastOrch is the last orchestrator that submitted a prompt here, and
	// when; a user's prompt does not clear it (#280: the hand-back goes
	// to it, and so do the chat's requests).
	lastOrch   Sender
	lastOrchAt time.Time
	// prev is the last submit before the latest one, so MarkSystemTurn can
	// give the latest back: the daemon's typed notice is not "the last
	// submit" (#363).
	prev Turn
	// turns are the prompts submitted and not yet ended by a Stop, oldest
	// first. Claude Code queues text typed during a turn and runs it as
	// the next turn, so a Stop ends the oldest one.
	turns []submittedTurn
}

type submittedTurn struct {
	origin TurnOrigin
	at     time.Time
	orch   Sender
}

// Sender is the orchestrator that submitted a prompt: its id and the
// machine whose daemon runs it. Every daemon has a first orchestrator,
// so the id alone does not say whose it is.
type Sender struct {
	ID      string
	Machine string
}

// Turn is one submitted prompt: who submitted it and when, and for the
// orchestrator's, which orchestrator it was.
type Turn struct {
	Origin       TurnOrigin
	At           time.Time
	Orchestrator Sender
}

func (t submittedTurn) public() Turn { return Turn{Origin: t.origin, At: t.at, Orchestrator: t.orch} }

func (s *turnOriginState) last() Turn {
	return Turn{Origin: s.origin, At: s.at, Orchestrator: s.orch}
}

// maxOpenTurns bounds the open-turn list against Stops that never come.
const maxOpenTurns = 8

// noteSubmitLocked records a submitted prompt. Caller holds p.mu.
func (p *Pane) noteSubmitLocked(now time.Time) {
	origin, orch := OriginUser, Sender{}
	if p.turn.queuedSubmit {
		p.turn.queuedSubmit = false
		origin, orch = OriginOrchestrator, p.turn.queuedOrch
	}
	p.turn.prev = p.turn.last()
	p.turn.origin, p.turn.at, p.turn.orch = origin, now, orch
	// With no turn running, earlier open turns ended without a Stop (an
	// interrupt, a crash): forget them so they do not shift later Stops.
	if p.agentState != proto.AgentStateWorking && p.agentState != proto.AgentStateAttention {
		p.turn.turns = p.turn.turns[:0]
	}
	if len(p.turn.turns) == maxOpenTurns {
		p.turn.turns = append(p.turn.turns[:0], p.turn.turns[1:]...)
	}
	p.turn.turns = append(p.turn.turns, submittedTurn{origin, now, orch})
}

// EndTurn records that a turn ended (a Stop) and returns whose it was:
// the oldest open turn. next is true when another submitted prompt is
// already waiting to run. With no open turn it returns the last origin.
func (p *Pane) EndTurn() (origin TurnOrigin, at time.Time, next bool) {
	t, next := p.FinishTurn()
	return t.Origin, t.At, next
}

// FinishTurn is EndTurn with the orchestrator that submitted the turn.
// A Stop with no open turn ended a turn no submit started (an inbox
// notice, a task's notification): it is nobody's, OriginNone (#280).
func (p *Pane) FinishTurn() (turn Turn, next bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.turn.turns) == 0 {
		return Turn{Origin: OriginNone}, false
	}
	head := p.turn.turns[0]
	p.turn.turns = append(p.turn.turns[:0], p.turn.turns[1:]...)
	return head.public(), len(p.turn.turns) > 0
}

// LastOrchestrator is the last orchestrator that submitted a prompt in
// this pane, and when; zero if none has.
func (p *Pane) LastOrchestrator() (Sender, time.Time) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.turn.lastOrch, p.turn.lastOrchAt
}

// TurnOrigin reports who submitted the last prompt and when.
func (p *Pane) TurnOrigin() (TurnOrigin, time.Time) {
	t := p.LastTurn()
	return t.Origin, t.At
}

// LastTurn is the last submitted prompt, with its orchestrator.
func (p *Pane) LastTurn() Turn {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.turn.last()
}

// MarkOrchestratorTurn records that orchestrator orch has just submitted
// a prompt (called by chats.Send after its Enter). When the pane is
// waking and the prompt is still queued, the submit the queue later
// delivers is counted as that orchestrator's too.
func (p *Pane) MarkOrchestratorTurn(at time.Time, orch Sender) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.turn.origin, p.turn.at, p.turn.orch = OriginOrchestrator, at, orch
	p.turn.lastOrch, p.turn.lastOrchAt = orch, at
	p.turn.queuedSubmit = p.wake.inFlight && len(p.wake.queue) > 0
	if p.turn.queuedSubmit {
		p.turn.queuedOrch = orch
		return // the submit is noted when the queue is delivered
	}
	// The Enter chats.Send just typed was noted as a submit; it is ours.
	mine := submittedTurn{OriginOrchestrator, at, orch}
	if n := len(p.turn.turns); n > 0 {
		p.turn.turns[n-1] = mine
	} else {
		p.turn.turns = append(p.turn.turns, mine)
	}
}

// RunningTurn is whose turn is running now: the oldest open turn, or the
// last origin when none is open.
func (p *Pane) RunningTurn() (TurnOrigin, time.Time) {
	t := p.CurrentTurn()
	return t.Origin, t.At
}

// CurrentTurn is RunningTurn with the orchestrator that submitted it.
func (p *Pane) CurrentTurn() Turn {
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.turn.turns) > 0 {
		return p.turn.turns[0].public()
	}
	return p.turn.last()
}

// MarkSystemTurn records that the prompt just submitted was the daemon's
// own (an inbox notice typed in), not the user's: the turn it opened is
// nobody's, the last submit stays what it was before, and the chat's
// orchestrator is left alone (#363).
func (p *Pane) MarkSystemTurn(at time.Time) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.turn.origin, p.turn.at, p.turn.orch = p.turn.prev.Origin, p.turn.prev.At, p.turn.prev.Orchestrator
	if n := len(p.turn.turns); n > 0 {
		p.turn.turns[n-1] = submittedTurn{OriginNone, at, Sender{}}
	}
}

// Attach makes orch this chat's orchestrator without a prompt: its
// requests and reports go there from now on (attach_chat, #363).
func (p *Pane) Attach(orch Sender, at time.Time) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.turn.lastOrch, p.turn.lastOrchAt = orch, at
}
