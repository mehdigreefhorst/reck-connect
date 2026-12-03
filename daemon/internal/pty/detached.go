package pty

import (
	"errors"
	"io"
	"os"
	"os/exec"
	"strings"
	"sync"
	"syscall"

	"github.com/creack/pty"
	"github.com/rudie-verweij/reck-connect/daemon/internal/launcher"
)

// LaunchArgv is a copy of the argv the pane's current child was started
// with; nil before the first start.
func (p *Pane) LaunchArgv() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.Cmd == nil || len(p.Cmd.Args) == 0 {
		return nil
	}
	return append([]string(nil), p.Cmd.Args...)
}

// ForkEnv is the environment for a process that is not a pane: the
// panes' base environment, a terminal type, and no RECK_* variable (no
// pane id, hook secret or orchestrator token).
func ForkEnv() []string {
	base := paneBaseEnv()
	out := make([]string, 0, len(base)+1)
	for _, kv := range base {
		if strings.HasPrefix(kv, "RECK_") || strings.HasPrefix(kv, "TERM=") {
			continue
		}
		out = append(out, kv)
	}
	return append(out, "TERM=xterm-256color")
}

// DetachedProc is a process started in its own pseudo-terminal that is
// not a pane: no subscribers, no replay, its output drained and dropped.
type DetachedProc struct {
	pid    int
	handle *launcher.PaneHandle
	cmd    *exec.Cmd
	tty    *os.File

	waitOnce sync.Once
	waitErr  error
	exited   chan struct{}
}

// SpawnDetached starts argv in a cols×rows pseudo-terminal, through the
// pane launcher when one is set (as panes are), and drains its output.
func SpawnDetached(argv []string, cwd string, env []string, cols, rows int) (*DetachedProc, error) {
	if len(argv) == 0 {
		return nil, errors.New("empty argv")
	}
	d := &DetachedProc{exited: make(chan struct{})}
	if paneLauncher != nil {
		h, err := paneLauncher.SpawnPane(launcher.SpawnRequest{Argv: argv, Env: env, Dir: cwd, Cols: cols, Rows: rows})
		if err != nil {
			return nil, err
		}
		d.pid, d.handle, d.tty = h.Pid, h, h.Tty
		go func() {
			<-h.ExitCh
			h.Close()
			close(d.exited)
		}()
	} else {
		c := exec.Command(argv[0], argv[1:]...)
		c.Dir = cwd
		c.Env = env
		f, err := pty.StartWithSize(c, &pty.Winsize{Cols: uint16(cols), Rows: uint16(rows)})
		if err != nil {
			return nil, err
		}
		d.pid, d.cmd, d.tty = c.Process.Pid, c, f
		go func() {
			d.waitErr = c.Wait()
			close(d.exited)
		}()
	}
	go func() { _, _ = io.Copy(io.Discard, d.tty) }()
	return d, nil
}

func (d *DetachedProc) Pid() int { return d.pid }

// Kill stops the process and its process group.
func (d *DetachedProc) Kill() error {
	select {
	case <-d.exited:
		return nil
	default:
	}
	_ = syscall.Kill(-d.pid, syscall.SIGKILL)
	if d.handle != nil {
		_ = d.handle.Kill(int(syscall.SIGKILL))
	}
	err := syscall.Kill(d.pid, syscall.SIGKILL)
	if errors.Is(err, syscall.ESRCH) {
		return nil
	}
	return err
}

// Wait blocks until the process has exited and closes its terminal.
func (d *DetachedProc) Wait() error {
	<-d.exited
	d.waitOnce.Do(func() { _ = d.tty.Close() })
	return d.waitErr
}

// CurrentCwd is the directory the pane's current child was started in.
func (p *Pane) CurrentCwd() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.Cwd
}
