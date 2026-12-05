package pty

import (
	"errors"
	"os/exec"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

// Phase 3: a holder started through reck-pane-launcher (inside a systemd
// scope) is not the daemon's child. The backend then has no Gone channel
// for the holder's life; it uses the launcher's exit notice during the
// start and the pid from the holder's hello afterwards.

// launchedHost hands out fake holders as if started through the launcher:
// a pid, no Gone, an early-exit channel and a release hook.
type launchedHost struct {
	*fakeHolderHost
	pid      int           // the started process; 0: use the fake's pid
	early    chan struct{} // closed: the process exited during the start
	why      string
	released atomic.Int32
	noDial   bool // nothing ever listens
}

func (h *launchedHost) Start(req holderStartRequest) (holderProcess, error) {
	p, err := h.fakeHolderHost.Start(req)
	if err != nil {
		return p, err
	}
	if h.pid != 0 {
		p.Pid = h.pid
	}
	p.Gone = nil
	p.early = h.early
	p.earlyWhy = func() string { return h.why }
	p.release = func() { h.released.Add(1) }
	return p, nil
}

func (h *launchedHost) Dial(sock string) (holderConn, error) {
	if h.noDial {
		return nil, &errNotListening{}
	}
	return h.fakeHolderHost.Dial(sock)
}

type errNotListening struct{}

func (*errNotListening) Error() string { return "connect: no such file or directory" }

// A failed systemd-run (the scope unit could not be created) ends the
// started process at once; the start fails right away with what it said,
// rather than after the whole socket timeout.
func TestHolderBackend_earlyExitFailsFast(t *testing.T) {
	early := make(chan struct{})
	close(early)
	host := &launchedHost{fakeHolderHost: newFakeHolderHost(t), early: early, noDial: true,
		why: "exit code 1: Failed to start transient scope unit: Unit reck-pane-p_x.scope already exists."}
	begin := time.Now()
	_, err := startHolderBackend(host, holderStartRequest{PaneID: "p_x", Argv: []string{"sh"}}, nil)
	if err == nil {
		t.Fatal("start succeeded")
	}
	if d := time.Since(begin); d > time.Second {
		t.Fatalf("early exit noticed after %v", d)
	}
	if !strings.Contains(err.Error(), "already exists") || !strings.Contains(err.Error(), "exited before listening") {
		t.Fatalf("err = %v", err)
	}
	if n := host.released.Load(); n != 1 {
		t.Fatalf("released %d times, want 1", n)
	}
}

// Without an early-exit signal, a holder that never listens still fails
// after the socket timeout.
func TestHolderBackend_neverListensTimesOut(t *testing.T) {
	old := holderStartTimeout
	holderStartTimeout = 200 * time.Millisecond
	t.Cleanup(func() { holderStartTimeout = old })
	host := &launchedHost{fakeHolderHost: newFakeHolderHost(t), early: make(chan struct{}), noDial: true}
	if _, err := startHolderBackend(host, holderStartRequest{PaneID: "p_y", Argv: []string{"sh"}}, nil); err == nil || !strings.Contains(err.Error(), "not reachable") {
		t.Fatalf("err = %v", err)
	}
	if n := host.released.Load(); n != 1 {
		t.Fatalf("released %d times, want 1", n)
	}
}

// The release (closing the launcher's control connection and the small
// pty) happens once the holder is up, not before: before its hello the
// holder may not yet have caught SIGHUP.
func TestHolderBackend_releasedAfterHello(t *testing.T) {
	host := &launchedHost{fakeHolderHost: newFakeHolderHost(t), early: make(chan struct{})}
	b, err := startHolderBackend(host, holderStartRequest{PaneID: "p_r", Argv: []string{"sh"}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if stop, err := b.prepareStop(false); err == nil {
			stop()
		}
	})
	if n := host.released.Load(); n != 1 {
		t.Fatalf("released %d times, want 1", n)
	}
	if b.proc.Gone != nil {
		t.Fatal("a launched holder got a Gone channel")
	}
}

// The socket answered, but by another process than the one we started
// (a holder of the same pane id that was already there): not ours, so it
// is neither used nor stopped.
func TestHolderBackend_helloPidMustMatchStartedPid(t *testing.T) {
	var killed atomic.Int32
	old := killHolderProc
	killHolderProc = func(holderProcess) { killed.Add(1) }
	t.Cleanup(func() { killHolderProc = old })

	host := &launchedHost{fakeHolderHost: newFakeHolderHost(t), pid: 999999, early: make(chan struct{})}
	_, err := startHolderBackend(host, holderStartRequest{PaneID: "p_m", Argv: []string{"sh"}}, nil)
	if err == nil || !strings.Contains(err.Error(), "999999") {
		t.Fatalf("err = %v", err)
	}
	if _, _, _, stops, _, _, _ := host.holder(t, "p_m").snapshot(); stops != 0 {
		t.Fatalf("stopped a holder that is not ours (stops = %d)", stops)
	}
	waitFor(t, 2*time.Second, "our own process killed", func() bool { return killed.Load() == 1 })
}

// sessionLeader starts `sleep` in its own session, like a holder or a
// chat: its pid is its process group.
func sessionLeader(t *testing.T) (*exec.Cmd, <-chan error) {
	t.Helper()
	c := exec.Command("sleep", "60")
	c.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := c.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- c.Wait() }()
	t.Cleanup(func() { _ = c.Process.Kill() })
	return c, done
}

func waitKilled(t *testing.T, what string, done <-chan error) {
	t.Helper()
	select {
	case err := <-done:
		var ee *exec.ExitError
		if !errors.As(err, &ee) {
			t.Fatalf("%s: wait = %v", what, err)
		}
	case <-time.After(5 * time.Second):
		t.Fatalf("%s still running", what)
	}
}

// forceKill on a holder we are not the parent of: the child's group and
// the holder are killed by the pids the hello named.
func TestHolderBackend_forceKillUsesHelloPid(t *testing.T) {
	holderProc, holderDone := sessionLeader(t)
	child, childDone := sessionLeader(t)
	host := &launchedHost{fakeHolderHost: newFakeHolderHost(t), pid: holderProc.Process.Pid, early: make(chan struct{})}
	host.onStart = func(h *fakeHolder) {
		h.pid = holderProc.Process.Pid
		h.childPid = child.Process.Pid
	}
	b, err := startHolderBackend(host, holderStartRequest{PaneID: "p_k", Argv: []string{"sh"}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if b.holderPid != holderProc.Process.Pid {
		t.Fatalf("holderPid = %d", b.holderPid)
	}
	b.forceKill()
	waitKilled(t, "child", childDone)
	waitKilled(t, "holder", holderDone)
}

// A hello pid that is no longer a session leader was recycled: forceKill
// leaves it alone.
func TestHolderBackend_forceKillSkipsRecycledPid(t *testing.T) {
	c := exec.Command("sleep", "60") // same process group as the test: not a leader
	if err := c.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- c.Wait() }()
	defer func() { _ = c.Process.Kill(); <-done }()

	host := &launchedHost{fakeHolderHost: newFakeHolderHost(t), pid: c.Process.Pid, early: make(chan struct{})}
	host.onStart = func(h *fakeHolder) { h.pid = c.Process.Pid; h.childPid = 999998 }
	b, err := startHolderBackend(host, holderStartRequest{PaneID: "p_rc", Argv: []string{"sh"}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	b.forceKill()
	select {
	case err := <-done:
		t.Fatalf("killed a process that is not a holder: %v", err)
	case <-time.After(200 * time.Millisecond):
	}
}

// killHolderProcess on a process we are not the parent of: SIGTERM, then
// it is polled until gone.
func TestKillHolderProcess_notOurChild(t *testing.T) {
	c, done := sessionLeader(t)
	killHolderProcess(holderProcess{Pid: c.Process.Pid})
	waitKilled(t, "holder", done)
}
