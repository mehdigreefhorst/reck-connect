package pty

import (
	"errors"

	"github.com/rudie-verweij/reck-connect/proto"
)

// wakeQueueLimit caps the input held for a pane that is being woken.
const wakeQueueLimit = 64 * 1024

// ErrWakeQueueFull is returned when more input arrives for a waking pane
// than wakeQueueLimit allows. The frame is not queued.
var ErrWakeQueueFull = errors.New("pane is waking: input queue is full")

// wakeState is a pane's bookkeeping while it goes from hibernated back to
// running. All fields are guarded by Pane.mu.
//
// A wake has two phases: the restart (new child spawned) and the flush
// (queued input written once the agent is ready). inFlight covers both,
// so input arriving in either phase queues up behind what is already
// waiting instead of overtaking it.
type wakeState struct {
	inFlight bool
	queue    []byte
	// done is closed when the restart phase ends, successfully or not;
	// err then holds the outcome.
	done chan struct{}
	err  error
	// ready is closed when the agent reports its session has started.
	ready       chan struct{}
	readyClosed bool
}

type wakeDecision int

const (
	// wakePassThrough: no wake involved, write to the child as usual.
	wakePassThrough wakeDecision = iota
	// wakeStart: the pane was hibernated; this input starts the wake.
	wakeStart
	// wakeQueued: a wake is in flight; the input waits its turn.
	wakeQueued
	// wakeDropped: terminal chatter for a sleeping pane; discarded.
	wakeDropped
	// wakeFull: the queue is at its limit; the input is refused.
	wakeFull
	// wakeStartAfterPark: the pane is in the middle of being hibernated.
	// The input is kept and the wake starts as soon as the pane parks.
	wakeStartAfterPark
)

// beginWakeLocked marks a wake as started. Caller holds p.mu.
func (p *Pane) beginWakeLocked(initial []byte) {
	p.wake = wakeState{
		inFlight: true,
		queue:    append([]byte(nil), initial...),
		done:     make(chan struct{}),
		ready:    make(chan struct{}),
	}
}

// wakeEnqueue decides what happens to one frame of input.
func (p *Pane) wakeEnqueue(data []byte) wakeDecision {
	user := IsUserInput(data)
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.wake.inFlight {
		if !user {
			// Replies to the new child's terminal queries must reach it
			// right away; they are not something to hold back.
			return wakePassThrough
		}
		if len(p.wake.queue)+len(data) > wakeQueueLimit {
			return wakeFull
		}
		p.wake.queue = append(p.wake.queue, data...)
		return wakeQueued
	}
	if p.hibernating && user {
		// The child is being stopped and its terminal is already closed:
		// a write now would be lost. Hold the input and wake the pane the
		// moment it has parked.
		p.beginWakeLocked(data)
		return wakeStartAfterPark
	}
	if p.state != proto.PaneStateHibernated {
		return wakePassThrough
	}
	if !user {
		return wakeDropped
	}
	p.beginWakeLocked(data)
	return wakeStart
}

// exitedChan returns the channel that closes when the current child has
// gone and the pane has settled into its next state.
func (p *Pane) exitedChan() chan struct{} {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.exited
}

// wakeBegin starts a wake with no input (an explicit WakePane). It
// returns whether this caller owns the wake, and the channel that closes
// when the restart phase ends (nil if the pane needs no wake).
func (p *Pane) wakeBegin() (owner bool, done chan struct{}) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.wake.inFlight {
		return false, p.wake.done
	}
	if p.state != proto.PaneStateHibernated {
		return false, nil
	}
	p.beginWakeLocked(nil)
	return true, p.wake.done
}

// wakeRestartDone records the outcome of the restart phase. On failure
// the wake is over and queued input is dropped.
func (p *Pane) wakeRestartDone(err error) {
	p.mu.Lock()
	p.wake.err = err
	done := p.wake.done
	if err != nil {
		p.wake.inFlight = false
		p.wake.queue = nil
		// The queued orchestrator prompt is dropped with the queue.
		p.turn.queuedSubmit = false
	}
	p.mu.Unlock()
	close(done)
}

func (p *Pane) wakeErr() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.wake.err
}

// signalWakeReady is called when the agent reports session start.
func (p *Pane) signalWakeReady() {
	p.mu.Lock()
	defer p.mu.Unlock()
	if !p.wake.inFlight || p.wake.readyClosed || p.wake.ready == nil {
		return
	}
	p.wake.readyClosed = true
	close(p.wake.ready)
}

// wakeTakeQueue hands over what is queued. When the queue is empty the
// wake ends (inFlight cleared) and ok is false; taking and ending under
// one lock is what keeps later input from overtaking queued input.
func (p *Pane) wakeTakeQueue() (data []byte, ok bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.wake.queue) == 0 {
		p.wake.inFlight = false
		return nil, false
	}
	data = p.wake.queue
	p.wake.queue = nil
	return data, true
}

// wakeAbort ends the flush phase without delivering (child died).
func (p *Pane) wakeAbort() {
	p.mu.Lock()
	p.wake.inFlight = false
	p.wake.queue = nil
	p.turn.queuedSubmit = false
	p.mu.Unlock()
}

// launchEnvCopy returns the extra environment the pane was last started
// with.
func (p *Pane) launchEnvCopy() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]string(nil), p.launchEnv...)
}
