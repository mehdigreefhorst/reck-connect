package pty

import (
	"errors"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"sync"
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

// retryHost: the first start's process exits early; retryStart hands out
// a working one.
type retryHost struct {
	*launchedHost
	mu      sync.Mutex
	retries []string // "<attempt>: <cause>"
	refuse  bool     // retryStart gives up
}

func (h *retryHost) retryStart(req holderStartRequest, failed holderProcess, attempt int, cause error) (holderProcess, error) {
	h.mu.Lock()
	h.retries = append(h.retries, strconv.Itoa(attempt)+": "+cause.Error())
	h.mu.Unlock()
	if h.refuse {
		return holderProcess{}, errNoHolderRetry
	}
	h.launchedHost.noDial = false
	h.launchedHost.early = make(chan struct{})
	return h.launchedHost.Start(req)
}

// A start whose scope could not be created is retried through the host
// (which clears a stale unit, or falls back to a plain child): the chat
// starts, just without surviving a restart.
func TestHolderBackend_earlyExitIsRetried(t *testing.T) {
	early := make(chan struct{})
	close(early)
	lh := &launchedHost{fakeHolderHost: newFakeHolderHost(t), early: early, noDial: true,
		why: "exit code 1: Failed to start transient scope unit: Access denied"}
	host := &retryHost{launchedHost: lh}
	b, err := startHolderBackend(host, holderStartRequest{PaneID: "p_rt", Argv: []string{"sh"}}, nil)
	if err != nil {
		t.Fatalf("start with a retry: %v", err)
	}
	t.Cleanup(func() {
		if stop, err := b.prepareStop(false); err == nil {
			stop()
		}
	})
	if len(host.retries) != 1 || !strings.HasPrefix(host.retries[0], "1: ") || !strings.Contains(host.retries[0], "Access denied") {
		t.Fatalf("retries = %q", host.retries)
	}
	if n := lh.released.Load(); n != 2 {
		t.Fatalf("released %d times, want once per start", n)
	}
}

func TestHolderBackend_earlyExitRetryRefused(t *testing.T) {
	early := make(chan struct{})
	close(early)
	lh := &launchedHost{fakeHolderHost: newFakeHolderHost(t), early: early, noDial: true, why: "exit code 1: nope"}
	host := &retryHost{launchedHost: lh, refuse: true}
	if _, err := startHolderBackend(host, holderStartRequest{PaneID: "p_rr", Argv: []string{"sh"}}, nil); err == nil || !strings.Contains(err.Error(), "nope") {
		t.Fatalf("err = %v", err)
	}
}

// endedHost records holderEnded calls.
type endedHost struct {
	*fakeHolderHost
	mu    sync.Mutex
	ended []string // "<pane> final=<bool>"
	block chan struct{}
}

func (h *endedHost) holderEnded(proc holderProcess, paneID string, final bool) {
	if h.block != nil {
		<-h.block
	}
	h.mu.Lock()
	h.ended = append(h.ended, paneID+" final="+strconv.FormatBool(final))
	h.mu.Unlock()
}

func (h *endedHost) calls() []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]string(nil), h.ended...)
}

// A stop we asked for (close, delete, sleep) or a collected exit tells the
// host the holder is over, before Wait returns, so a wake can't race the
// cleanup of the old scope. A close is final; a sleep is not.
func TestHolderBackend_endedAfterStop(t *testing.T) {
	for _, tc := range []struct {
		strict bool
		want   string
	}{{false, "p_e final=true"}, {true, "p_e final=false"}} {
		host := &endedHost{fakeHolderHost: newFakeHolderHost(t), block: make(chan struct{})}
		b, err := startHolderBackend(host, holderStartRequest{PaneID: "p_e", Argv: []string{"sh"}}, nil)
		if err != nil {
			t.Fatal(err)
		}
		_ = drain(b)
		stop, _ := b.prepareStop(tc.strict)
		stop()
		waited := make(chan int, 1)
		go func() { waited <- b.Wait() }()
		select {
		case <-waited:
			t.Fatal("Wait returned before the host cleaned up")
		case <-time.After(100 * time.Millisecond):
		}
		close(host.block)
		<-waited
		if got := host.calls(); len(got) != 1 || got[0] != tc.want {
			t.Fatalf("strict=%v: ended = %q, want %q", tc.strict, got, tc.want)
		}
	}
}

func TestHolderBackend_endedAfterOwnExit(t *testing.T) {
	host := &endedHost{fakeHolderHost: newFakeHolderHost(t)}
	b, err := startHolderBackend(host, holderStartRequest{PaneID: "p_x2", Argv: []string{"sh"}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	_ = drain(b)
	host.holder(t, "p_x2").exitWith(0)
	waitCode(t, b)
	if got := host.calls(); len(got) != 1 || got[0] != "p_x2 final=false" {
		t.Fatalf("ended = %q", got)
	}
}

// Another client took the holder over: it is not ours to clean up.
func TestHolderBackend_notEndedWhenReplaced(t *testing.T) {
	host := &endedHost{fakeHolderHost: newFakeHolderHost(t)}
	b, err := startHolderBackend(host, holderStartRequest{PaneID: "p_rp", Argv: []string{"sh"}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	_ = drain(b)
	host.holder(t, "p_rp").replace()
	waitCode(t, b)
	if got := host.calls(); len(got) != 0 {
		t.Fatalf("ended = %q", got)
	}
}

// A pid in some other cgroup than the pane's scope is not our holder,
// even if it leads its own group (Linux; elsewhere only the group check).
func TestHolderProcAlive_scopeCheck(t *testing.T) {
	c, _ := sessionLeader(t)
	pid := c.Process.Pid
	if !holderProcAlive(pid, "") {
		t.Fatal("a session leader with no scope to check is not alive")
	}
	inScope := holderProcAlive(pid, "reck-test-pane-p_nowhere.scope")
	if runtime.GOOS == "linux" && inScope {
		t.Fatal("a process outside the pane's scope passed as its holder")
	}
	if runtime.GOOS != "linux" && !inScope {
		t.Fatal("scope check applied where there is no /proc")
	}
}
