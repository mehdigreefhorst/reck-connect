package holder

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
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
	return &child{cmd: cmd, pid: cmd.Process.Pid, master: master}, nil
}

// wait reaps the child and returns its real wait status.
func (c *child) wait() proto.ExitStatus {
	err := c.cmd.Wait()
	ps := c.cmd.ProcessState
	if ps == nil {
		return proto.ExitStatus{Code: -1}
	}
	if ws, ok := ps.Sys().(syscall.WaitStatus); ok && ws.Signaled() {
		return proto.ExitStatus{Code: -1, Signal: int(ws.Signal())}
	}
	if err != nil && ps.ExitCode() < 0 {
		return proto.ExitStatus{Code: -1}
	}
	return proto.ExitStatus{Code: ps.ExitCode()}
}

func (c *child) signalGroup(sig syscall.Signal) error {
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
	_ = c.signalGroup(sig)
	self := os.Getpid()
	for _, pid := range sessionMembers(c.pid) {
		if pid != self {
			_ = syscall.Kill(pid, sig)
		}
	}
}

func (c *child) sessionAlive() bool {
	return syscall.Kill(-c.pid, 0) == nil || len(sessionMembers(c.pid)) > 0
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
