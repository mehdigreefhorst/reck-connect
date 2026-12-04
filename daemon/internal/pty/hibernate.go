package pty

import (
	"errors"
	"fmt"
	"syscall"
	"time"

	"github.com/rudie-verweij/reck-connect/proto"
)

// Hibernation: a pane that keeps its identity but not its process.
//
// A hibernated pane is the same *Pane — same ID, subscribers, replay
// buffer, cleanup hooks — with Cmd/Tty cleared. Websocket clients stay
// connected and never see an "exit"; the next user input makes the
// Manager call Restart, and output simply continues.
//
// The Manager decides when (idle policy, lazy boot restore) and with
// what argv; this file only owns the per-pane mechanics.

// ErrPaneHibernated is returned by Write on a hibernated pane. Input
// for such a pane must go through Manager.DeliverInput, which wakes it.
var ErrPaneHibernated = errors.New("pane is hibernated")

// SleepingLine is the one line a hibernated pane shows.
const SleepingLine = "Sleeping to save memory. Start typing to resume."

// sleepingBanner is written to the replay buffer and to subscribers when
// a pane hibernates. The leading sequences switch off focus reporting,
// mouse reporting and bracketed paste: the child that enabled them is
// gone, and a terminal left in those modes would keep sending reports
// nobody reads.
const sleepingBanner = "\x1b[?1004l\x1b[?1000l\x1b[?1002l\x1b[?1003l\x1b[?1006l\x1b[?2004l" +
	"\r\n\x1b[2m" + SleepingLine + "\x1b[0m\r\n"

const (
	defaultCols = 80
	defaultRows = 24
)

// NewDormant returns a pane that is hibernated from birth: registered
// identity, no child. Used by the boot restore so previously-live Claude
// panes come back without spawning a process each.
func NewDormant(projectID string, kind proto.PaneKind) *Pane {
	p := New(projectID, kind)
	p.state = proto.PaneStateHibernated
	close(p.exited)
	p.replay.write([]byte(sleepingBanner))
	return p
}

// IsHibernated reports whether the pane is parked without a child.
func (p *Pane) IsHibernated() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.state == proto.PaneStateHibernated
}

// Pid returns the child's pid, or false when the pane has no child.
func (p *Pane) Pid() (int, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.Cmd == nil || p.Cmd.Process == nil {
		return 0, false
	}
	return p.Cmd.Process.Pid, true
}

// LastInputAt is when input was last written to the child. Zero if never.
func (p *Pane) LastInputAt() time.Time {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.lastInputAt
}

// StartedAt is when the current child was started (or last woken).
func (p *Pane) StartedAt() time.Time {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.startedAt
}

// Hibernate stops the child and parks the pane. It returns once the
// child has exited and the pane is hibernated.
//
// It fails if the pane is not running. If the child does not exit within
// timeout an error is returned, but the pane stays marked: its terminal
// is already closed, so when the child does die the pane still lands in
// hibernated rather than looking like a crash.
func (p *Pane) Hibernate(timeout time.Duration) error {
	return p.hibernate(timeout, false, time.Time{})
}

// HibernateIfIdle is Hibernate with the safety checks done under the
// pane lock, so nothing can slip in between "looks idle" and "stopped":
// it refuses a pane whose agent is working or waiting on a permission
// prompt, and a pane that is in the middle of being woken.
func (p *Pane) HibernateIfIdle(timeout time.Duration) error {
	return p.hibernate(timeout, true, time.Time{})
}

// HibernateIfQuietSince is HibernateIfIdle for a caller that measured
// the pane's idleness at some earlier moment: it also refuses when the
// pane received input, or was started, after that measurement. Deciding
// and stopping are not atomic (the idle sweep lists processes in
// between), and a prompt submitted in that gap has not yet flipped the
// agent state to working.
func (p *Pane) HibernateIfQuietSince(timeout time.Duration, measured time.Time) error {
	return p.hibernate(timeout, true, measured)
}

// getpgid is syscall.Getpgid, replaceable in tests.
var getpgid = syscall.Getpgid

func (p *Pane) hibernate(timeout time.Duration, requireIdle bool, quietSince time.Time) error {
	if requireIdle {
		// A writer holds the input lock from its checks to its last Enter;
		// stopping the agent in between would queue its text for the next
		// one. Taken before p.mu, as writers do.
		if !p.inputMu.TryLock() {
			return errors.New("cannot hibernate: a message is being typed into it")
		}
		defer p.inputMu.Unlock()
	}
	p.mu.Lock()
	if p.retrying {
		p.mu.Unlock()
		return errors.New("cannot hibernate: pane is restarting after its resume exited")
	}
	if p.state != proto.PaneStateRunning || p.Cmd == nil || p.hibernating {
		state := p.state
		p.mu.Unlock()
		return fmt.Errorf("cannot hibernate pane in state %q", state)
	}
	if requireIdle {
		if p.wake.inFlight {
			p.mu.Unlock()
			return errors.New("cannot hibernate: pane is being woken")
		}
		if p.agentState == proto.AgentStateWorking || p.agentState == proto.AgentStateAttention {
			agent := p.agentState
			p.mu.Unlock()
			return fmt.Errorf("cannot hibernate: agent is %q", agent)
		}
	}
	if !quietSince.IsZero() && (p.lastInputAt.After(quietSince) || p.startedAt.After(quietSince)) {
		p.mu.Unlock()
		return errors.New("cannot hibernate: pane was used after it was measured idle")
	}
	// Decide whether the child can be stopped before touching anything.
	// killGroupAsync refuses a group it cannot signal safely; committing
	// first would close the terminal of a process that then never dies,
	// leaving a pane that is neither running nor asleep. Refuse instead
	// and leave the pane exactly as it was.
	cmd := p.Cmd
	pid, pgid := 0, 0
	if cmd.Process != nil {
		pid = cmd.Process.Pid
		if g, err := getpgid(pid); err == nil {
			pgid = g
			if pgid != pid || pgid == 1 || pgid == syscall.Getpgrp() {
				p.mu.Unlock()
				return fmt.Errorf("cannot hibernate: process group %d of pid %d cannot be stopped safely", pgid, pid)
			}
		}
	}
	p.hibernating = true
	tty, exited := p.Tty, p.exited
	p.mu.Unlock()

	// Same stop sequence as Kill (SIGTERM the group, SIGKILL after the
	// grace period, close the PTY) minus runCleanup: the pane lives on.
	if pgid > 0 {
		go p.killGroupAsync(pid, pgid)
	}
	if tty != nil {
		tty.Close()
	}

	var timer <-chan time.Time
	if timeout > 0 {
		t := time.NewTimer(timeout)
		defer t.Stop()
		timer = t.C
	}
	select {
	case <-exited:
		return nil
	case <-timer:
		// Past SIGTERM and the group SIGKILL and still here: kill the
		// leader directly as a last resort. The pane stays marked as
		// going to sleep, so input typed meanwhile is kept and wakes it
		// once the process is gone.
		if pid > 0 {
			_ = syscall.Kill(pid, syscall.SIGKILL)
		}
		return fmt.Errorf("pane child did not exit within %s", timeout)
	}
}

// finalizeHibernate is finalizeExit's other branch: the child is gone
// because we stopped it, so park the pane instead of ending it. No Exit
// fan-out, no onExit callbacks, no cleanup.
func (p *Pane) finalizeHibernate() {
	p.mu.Lock()
	readDone := p.readDone
	p.mu.Unlock()
	// Let the read loop drain so any last output lands before the banner.
	if readDone != nil {
		select {
		case <-readDone:
		case <-time.After(time.Second):
		}
	}

	banner := []byte(sleepingBanner)
	p.mu.Lock()
	p.hibernating = false
	p.state = proto.PaneStateHibernated
	p.Cmd, p.Tty, p.launcherHandle = nil, nil, nil
	p.agentState = proto.AgentStateUnknown
	p.awaitingApproval = false
	p.replay.write(banner)
	subs := make([]*Subscriber, 0, len(p.subs))
	for _, s := range p.subs {
		subs = append(subs, s)
	}
	exited := p.exited
	p.mu.Unlock()

	for _, s := range subs {
		select {
		case s.Output <- banner:
		default:
		}
	}
	p.SetStoplight(proto.StoplightGray)
	close(exited)
}

// Restart starts a new child in a hibernated pane. Subscribers, replay
// buffer and identity carry over; the child gets the size last set via
// Resize (80x24 if none was).
func (p *Pane) Restart(argv []string, cwd string, extraEnv []string) error {
	p.mu.Lock()
	if p.state != proto.PaneStateHibernated {
		state := p.state
		p.mu.Unlock()
		return fmt.Errorf("cannot restart pane in state %q", state)
	}
	cols, rows := p.cols, p.rows
	if cols <= 0 {
		cols = defaultCols
	}
	if rows <= 0 {
		rows = defaultRows
	}
	prevExited := p.exited
	p.exited = make(chan struct{})
	p.state = proto.PaneStateRunning
	p.mu.Unlock()

	if err := p.Start(argv, cwd, cols, rows, extraEnv); err != nil {
		p.mu.Lock()
		p.state = proto.PaneStateHibernated
		p.exited = prevExited
		p.mu.Unlock()
		return err
	}
	return nil
}

// FailWake ends a hibernated pane whose wake failed: subscribers get msg
// as an error, then the exit, and the pane is torn down like any other
// exit. No-op unless the pane is hibernated.
func (p *Pane) FailWake(msg string) {
	p.finishDormant(-1, msg)
}

// finishDormant moves a hibernated pane to exited. It is the exit path
// for a pane with no child to wait on.
func (p *Pane) finishDormant(code int, errMsg string) {
	p.mu.Lock()
	if p.state != proto.PaneStateHibernated {
		p.mu.Unlock()
		return
	}
	p.state = proto.PaneStateExited
	p.exitCode = &code
	subs := make([]*Subscriber, 0, len(p.subs))
	for _, s := range p.subs {
		subs = append(subs, s)
	}
	exitCbs := make([]func(string), len(p.onExit))
	copy(exitCbs, p.onExit)
	p.onExit = nil
	p.mu.Unlock()

	for _, s := range subs {
		if errMsg != "" {
			select {
			case s.Err <- errMsg:
			default:
			}
		}
		select {
		case s.Exit <- code:
		default:
		}
	}
	for _, cb := range exitCbs {
		cb(p.ID)
	}
	p.runCleanup()
}
