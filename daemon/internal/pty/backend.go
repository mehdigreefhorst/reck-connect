package pty

import (
	"fmt"
	"os"
	"os/exec"
	"syscall"

	"github.com/creack/pty"

	"github.com/rudie-verweij/reck-connect/daemon/internal/launcher"
)

// paneBackend is the process and terminal behind a started pane. Two kinds
// exist:
//
//   - directBackend: today's path. The daemon holds the pty master; the child
//     was started by the daemon itself or by reck-pane-launcher.
//   - holderBackend: a reck-pane-holder owns the pty and the child; the
//     daemon talks to it over the holder socket (phase 2 of
//     docs/plans/chats-survive-daemon-restart.md, off by default).
//
// The Pane keeps one per running child, set by Start and cleared when the
// pane goes to sleep.
type paneBackend interface {
	// Read returns the child's terminal output. An error ends the pane's
	// read loop; io.EOF is a quiet end.
	Read(p []byte) (int, error)
	// Write sends input to the child's terminal.
	Write(p []byte) (int, error)
	// Resize sets the terminal size.
	Resize(cols, rows int) error
	// Wait blocks until the child has exited and returns its exit code
	// (-1 when it was killed by a signal or the status was lost).
	Wait() int
	// Pid is the child (the session and process-group leader).
	Pid() int
	// prepareStop decides how the child will be stopped and returns the
	// function that does it without blocking (SIGTERM, SIGKILL after a
	// grace period, terminal closed). With strict set it refuses, before
	// anything is touched, a child it cannot stop safely; Hibernate uses
	// that to leave such a pane running rather than half stopped.
	prepareStop(strict bool) (stop func(), err error)
	// forceKill is the last resort when a stop did not end the child in time.
	forceKill()
}

// directBackend is the pty held by the daemon: the behaviour every pane had
// before holders existed, kept byte for byte.
type directBackend struct {
	paneID string
	pid    int
	tty    *os.File
	cmd    *exec.Cmd            // direct spawn: the real Cmd, waited here
	handle *launcher.PaneHandle // launcher spawn: the launcher waits
}

// startDirect starts the child in a pty, through reck-pane-launcher when one
// is set, otherwise from inside the daemon. It returns the Cmd the pane
// exposes (a stub with the real pid in launcher mode, never started or
// waited) and the backend.
func startDirect(paneID string, spawnCmd []string, env []string, cwd string, cols, rows int) (*exec.Cmd, *directBackend, error) {
	if paneLauncher != nil {
		h, err := paneLauncher.SpawnPane(launcher.SpawnRequest{
			Argv: spawnCmd,
			Env:  env,
			Dir:  cwd,
			Cols: cols,
			Rows: rows,
		})
		if err != nil {
			return nil, nil, err
		}
		// Stub Cmd so existing readers (Pane.Info Pid, manager_test
		// asserting Cmd.Dir on restore) keep working unchanged. The
		// stub is never .Start'd or .Wait'd — those go through the
		// helper. Process is constructed via os.FindProcess so
		// .Process.Pid and best-effort .Process.Signal calls still
		// resolve the real child pid the helper handed us back.
		return stubCmd(spawnCmd, cwd, env, h.Pid), &directBackend{paneID: paneID, pid: h.Pid, tty: h.Tty, handle: h}, nil
	}
	c := exec.Command(spawnCmd[0], spawnCmd[1:]...)
	c.Dir = cwd
	c.Env = env
	winsize := &pty.Winsize{Cols: uint16(cols), Rows: uint16(rows)}
	f, err := pty.StartWithSize(c, winsize)
	if err != nil {
		return nil, nil, err
	}
	return c, &directBackend{paneID: paneID, pid: c.Process.Pid, tty: f, cmd: c}, nil
}

// stubCmd is the Cmd a pane exposes for a child it did not start itself.
func stubCmd(spawnCmd []string, cwd string, env []string, pid int) *exec.Cmd {
	proc, _ := os.FindProcess(pid)
	return &exec.Cmd{
		Path:    spawnCmd[0],
		Args:    append([]string(nil), spawnCmd...),
		Dir:     cwd,
		Env:     env,
		Process: proc,
	}
}

func (b *directBackend) Read(p []byte) (int, error)  { return b.tty.Read(p) }
func (b *directBackend) Write(p []byte) (int, error) { return b.tty.Write(p) }
func (b *directBackend) Pid() int                    { return b.pid }

func (b *directBackend) Resize(cols, rows int) error {
	return pty.Setsize(b.tty, &pty.Winsize{Cols: uint16(cols), Rows: uint16(rows)})
}

func (b *directBackend) Wait() int {
	if b.handle != nil {
		// Helper owns cmd.Wait; we receive the exit code over the
		// per-pane control conn. The helper sends -1 on conn EOF if
		// the child died without it observing a normal exit, so a
		// closed channel without a sent value (zero) means "clean
		// exit code 0" rather than "lost track of child".
		c, ok := <-b.handle.ExitCh
		if !ok {
			return -1
		}
		return c
	}
	err := b.cmd.Wait()
	if ee, ok := err.(*exec.ExitError); ok {
		return ee.ExitCode()
	} else if err != nil {
		return -1
	}
	return 0
}

// prepareStop resolves the child's process group SYNCHRONOUSLY, before the
// kill goroutine starts and before the pty master is closed. Two reasons
// (codex review of #243):
//   - Closing the daemon-side master fd tears down the controlling-terminal
//     session; the kernel signals the session leader with SIGHUP. Default
//     SIGHUP action is exit, so the leader can be reaped by waitLoop (direct
//     mode) or the helper's cmd.Wait (launcher mode) before the goroutine
//     ever runs.
//   - In launcher mode the helper owns Cmd.Wait independently of the
//     daemon — the leader can be reaped at any time, racing a
//     lazily-resolved Getpgid.
//
// If Getpgid races a reap and ESRCHs we lose the pgid; we'd fall back to
// single-pid SIGKILL on a possibly-recycled pid, and any descendants in the
// original pgroup (the orphan-leak this fix is for) survive untouched.
// Resolving here closes that window. If the leader is already reaped, the
// group kill is skipped — there's no group address to use.
//
// Deliberately does NOT close the launcher handle. Closing the per-pane
// control conn would make the daemon-side exit-reader goroutine see EOF and
// fire a synthetic -1 onto ExitCh, which closes p.exited inside
// finalizeExit — and killGroupAsync's 2s SIGTERM grace would then never
// escalate for a SIGTERM-trapping child (codex review v3 of issue #242).
func (b *directBackend) prepareStop(strict bool) (func(), error) {
	pid, pgid := b.pid, 0
	if pid > 0 {
		if g, err := getpgid(pid); err == nil {
			pgid = g
			if strict && (pgid != pid || pgid == 1 || pgid == syscall.Getpgrp()) {
				return nil, fmt.Errorf("cannot hibernate: process group %d of pid %d cannot be stopped safely", pgid, pid)
			}
		}
	}
	return func() {
		if pgid > 0 {
			// Process-group kill so all of claude's children (sub-shells,
			// greps, etc.) die together. In launcher mode the daemon is
			// not the child's parent, but kill(2) only requires same-uid
			// permission. The helper's cmd.Wait reaps the leader either
			// way and posts ExitNotice.
			go killGroupAsync(b.paneID, pid, pgid)
		}
		if b.tty != nil {
			b.tty.Close()
		}
	}, nil
}

func (b *directBackend) forceKill() {
	if b.pid > 0 {
		_ = syscall.Kill(b.pid, syscall.SIGKILL)
	}
}
