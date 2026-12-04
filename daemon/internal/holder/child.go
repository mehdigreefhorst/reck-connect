package holder

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/creack/pty"

	"github.com/rudie-verweij/reck-connect/daemon/internal/holder/proto"
)

// child is the chat process. pty.StartWithSize makes it a session and
// process-group leader (pgid == pid) with the pty as controlling terminal,
// exactly as the launcher does today. The holder is its parent.
type child struct {
	cmd    *exec.Cmd
	pid    int
	master *os.File

	reapOnce    sync.Once
	sessionGone atomic.Bool // pid may be reused: never signal its group/session

	// Seams for tests: wait for exit without reaping, and reap.
	waitExit func(pid int) (proto.ExitStatus, error)
	waitReap func() error
}

func startChild(cfg Config) (*child, error) {
	cmd := exec.Command(cfg.Argv[0], cfg.Argv[1:]...)
	cmd.Env = cfg.Env
	cmd.Dir = cfg.Dir
	ws := &pty.Winsize{Cols: uint16(cfg.Cols), Rows: uint16(cfg.Rows)}
	master, err := pty.StartWithSize(cmd, ws)
	if err != nil {
		return nil, fmt.Errorf("holder: start %q: %w", cfg.Argv[0], err)
	}
	return &child{cmd: cmd, pid: cmd.Process.Pid, master: master,
		waitExit: waitExitNoReap, waitReap: cmd.Wait}, nil
}

// exitStatus blocks until the child exits and returns its real status
// WITHOUT reaping it: the zombie keeps pid = pgid = sid reserved, so signals
// sent later (stop, the linger timeout) can't reach an unrelated process that
// was given the recycled pid. reap() releases it once stop is done.
//
// If the no-reap wait fails, it falls back to reaping now, which marks the
// session gone: it is never signalled again.
func (c *child) exitStatus() proto.ExitStatus {
	st, err := c.waitExit(c.pid)
	if err == nil {
		return st
	}
	c.reap()
	ps := c.cmd.ProcessState
	if ps == nil {
		st = proto.ExitStatus{Code: -1}
	} else {
		st = statusOf(ps.Sys().(syscall.WaitStatus))
	}
	return st
}

// reap collects the zombie and, from then on, never signals its pid, group
// or session again (the pid may be reused). Call it only once the child has
// exited, or it blocks until it does.
func (c *child) reap() {
	c.reapOnce.Do(func() {
		c.sessionGone.Store(true)
		_ = c.waitReap()
	})
}

func statusOf(ws syscall.WaitStatus) proto.ExitStatus {
	if ws.Signaled() {
		return proto.ExitStatus{Code: -1, Signal: int(ws.Signal())}
	}
	return proto.ExitStatus{Code: ws.ExitStatus()}
}

func (c *child) signalGroup(sig syscall.Signal) error {
	if c.sessionGone.Load() {
		return nil
	}
	err := syscall.Kill(-c.pid, sig)
	if errors.Is(err, syscall.ESRCH) {
		return nil
	}
	return err
}

// signalSession signals the leader's process group and every other process
// in the leader's session. Interactive shells put background jobs in their
// own process groups, so the group alone would miss them.
func (c *child) signalSession(sig syscall.Signal) {
	if c.sessionGone.Load() {
		return
	}
	_ = c.signalGroup(sig)
	self := os.Getpid()
	for _, pid := range sessionMembers(c.pid) {
		if pid != self && pid != c.pid {
			_ = syscall.Kill(pid, sig)
		}
	}
}

// sessionAlive reports whether anything besides the leader (which may be a
// zombie we keep on purpose) is left in the child's session.
func (c *child) sessionAlive() bool {
	for _, pid := range sessionMembers(c.pid) {
		if pid != c.pid {
			return true
		}
	}
	return false
}

// terminate sends SIGTERM to the session, waits up to grace for the leader to
// be reaped and the session to empty, then SIGKILLs whatever is left.
func (c *child) terminate(grace time.Duration, exited <-chan struct{}) {
	c.signalSession(syscall.SIGTERM)
	deadline := time.Now().Add(grace)
	tick := time.NewTicker(25 * time.Millisecond)
	defer tick.Stop()
	for time.Now().Before(deadline) {
		select {
		case <-exited:
			if !c.sessionAlive() {
				return
			}
		default:
		}
		<-tick.C
	}
	c.signalSession(syscall.SIGKILL)
}
