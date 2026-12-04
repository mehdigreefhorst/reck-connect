package pty

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/rudie-verweij/reck-connect/daemon/internal/config"
	"github.com/rudie-verweij/reck-connect/daemon/internal/events"
	"github.com/rudie-verweij/reck-connect/daemon/internal/sessions"
	"github.com/rudie-verweij/reck-connect/proto"
)

// hibEnv is a manager whose "claude" is a shell script that prints its
// argv, records that it started, and then behaves like `cat`.
type hibEnv struct {
	mgr     *Manager
	store   *sessions.Store
	projCwd string
	starts  string // file with one line per fake-claude start
}

func newHibEnv(t *testing.T) *hibEnv {
	t.Helper()
	return newHibEnvWith(t, "")
}

// newHibEnvWith lets a test run extra shell (e.g. a background child)
// inside the fake claude before it settles into `cat`.
func newHibEnvWith(t *testing.T, preamble string) *hibEnv {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	configPath := filepath.Join(dir, "projects.toml")
	if err := os.WriteFile(configPath, []byte(""), 0o600); err != nil {
		t.Fatal(err)
	}
	store, err := sessions.NewStore(filepath.Join(dir, "sessions"))
	if err != nil {
		t.Fatal(err)
	}
	projCwd := filepath.Join(dir, "proj")
	if err := os.MkdirAll(projCwd, 0o755); err != nil {
		t.Fatal(err)
	}
	starts := filepath.Join(dir, "starts")
	script := preamble + `printf 'ARGS:%s\n' "$*"; echo x >> '` + starts + `'; printf 'READY\n'; exec cat`
	mgr := NewManager(
		[]config.Project{{ID: "p1", Name: "P1", Cwd: projCwd, Shell: []string{"/bin/sh"}}},
		[]string{"/bin/sh", "-c", script, "--"},
		configPath,
		store,
	)
	t.Cleanup(func() {
		for _, p := range mgr.AllPanes() {
			p.Kill()
		}
		time.Sleep(50 * time.Millisecond)
	})
	return &hibEnv{mgr: mgr, store: store, projCwd: projCwd, starts: starts}
}

func (e *hibEnv) startCount(t *testing.T) int {
	t.Helper()
	b, err := os.ReadFile(e.starts)
	if err != nil {
		if os.IsNotExist(err) {
			return 0
		}
		t.Fatal(err)
	}
	return strings.Count(string(b), "\n")
}

func (e *hibEnv) waitStarts(t *testing.T, want int) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if e.startCount(t) >= want {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("fake claude starts = %d, want %d", e.startCount(t), want)
}

// claudePane creates a Claude pane and waits for the fake to be up.
func (e *hibEnv) claudePane(t *testing.T, opts CreatePaneOptions) (*Pane, *hibSub) {
	t.Helper()
	before := e.startCount(t)
	pane, err := e.mgr.CreatePaneWith("p1", proto.PaneKindClaude, 80, 24, opts)
	if err != nil {
		t.Fatalf("create pane: %v", err)
	}
	sid, _ := pane.CurrentSession()
	writeFakeTranscript(t, e.projCwd, sid)
	sub := subscribeForTest(pane)
	e.waitStarts(t, before+1)
	// Consume the first run's banner so tests only see what follows.
	if !strings.Contains(string(pane.ReplayTail(64*1024)), "READY") {
		sub.waitOutput(t, "READY", 5*time.Second)
	}
	drainOutput(sub, 100*time.Millisecond)
	return pane, sub
}

// drainOutput collects whatever arrives on the subscriber for d.
func drainOutput(s *hibSub, d time.Duration) string {
	var out strings.Builder
	deadline := time.After(d)
	for {
		select {
		case b := <-s.output:
			out.Write(b)
		case <-deadline:
			return out.String()
		}
	}
}

func setWakeFlushTimeout(t *testing.T, d time.Duration) {
	t.Helper()
	prev := wakeFlushTimeoutNanos.Swap(int64(d))
	t.Cleanup(func() { wakeFlushTimeoutNanos.Store(prev) })
}

func waitState(t *testing.T, p *Pane, want proto.PaneState) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if p.State() == want {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("pane state = %q, want %q", p.State(), want)
}

func TestHibernatePane_ThenInputWakesWithResume(t *testing.T) {
	setWakeFlushTimeout(t, 200*time.Millisecond)
	e := newHibEnv(t)
	pane, sub := e.claudePane(t, CreatePaneOptions{})
	id := pane.ID
	sid, _ := pane.CurrentSession()

	if err := e.mgr.HibernatePane(pane.ID); err != nil {
		t.Fatalf("HibernatePane: %v", err)
	}
	if !pane.IsHibernated() {
		t.Fatal("pane should be hibernated")
	}
	sub.waitOutput(t, SleepingLine, 2*time.Second)

	if err := e.mgr.DeliverInput(pane, []byte("zq\r")); err != nil {
		t.Fatalf("DeliverInput: %v", err)
	}
	out := sub.waitOutput(t, "READY", 5*time.Second)
	if !strings.Contains(out[strings.LastIndex(out, "READY"):], "zq") {
		sub.waitOutput(t, "zq", 5*time.Second)
	}
	if !strings.Contains(out, "--resume "+sid) {
		t.Fatalf("fake claude argv should carry --resume %s; output %q", sid, out)
	}
	if pane.State() != proto.PaneStateRunning {
		t.Fatalf("state = %q, want running", pane.State())
	}
	if pane.ID != id {
		t.Fatalf("pane id changed %s -> %s", id, pane.ID)
	}
	if got, ok := e.mgr.PaneByID(id); !ok || got != pane {
		t.Fatal("manager should still hold the same pane under the same id")
	}
	entry, ok, err := e.store.Get("p1", sid)
	if err != nil || !ok {
		t.Fatalf("session entry missing: ok=%v err=%v", ok, err)
	}
	if !entry.WasLive || entry.LastPaneID != id {
		t.Fatalf("entry WasLive=%v LastPaneID=%q, want true/%q", entry.WasLive, entry.LastPaneID, id)
	}
	if e.startCount(t) != 2 {
		t.Fatalf("fake claude starts = %d, want 2", e.startCount(t))
	}
}

func TestHibernate_MarksAsleep(t *testing.T) {
	e := newHibEnv(t)
	pane, _ := e.claudePane(t, CreatePaneOptions{})
	sid, _ := pane.CurrentSession()
	if err := e.mgr.HibernatePane(pane.ID); err != nil {
		t.Fatalf("HibernatePane: %v", err)
	}
	entry, _, _ := e.store.Get("p1", sid)
	if entry.Awake == nil || *entry.Awake {
		t.Fatalf("Awake = %v, want false after hibernation", entry.Awake)
	}
}

func TestWake_MarksAwake(t *testing.T) {
	setWakeFlushTimeout(t, 200*time.Millisecond)
	e := newHibEnv(t)
	pane, _ := e.claudePane(t, CreatePaneOptions{})
	sid, _ := pane.CurrentSession()
	if err := e.mgr.HibernatePane(pane.ID); err != nil {
		t.Fatalf("HibernatePane: %v", err)
	}
	if err := e.mgr.WakePane(pane.ID); err != nil {
		t.Fatalf("WakePane: %v", err)
	}
	entry, _, _ := e.store.Get("p1", sid)
	if entry.Awake == nil || !*entry.Awake {
		t.Fatalf("Awake = %v, want true after a wake", entry.Awake)
	}
}

// A wake that lands between the hibernation and its "asleep" write must
// win: the late write may not turn an awake chat's row back to asleep.
func TestHibernate_LateAsleepWriteLosesToAWake(t *testing.T) {
	setWakeFlushTimeout(t, 200*time.Millisecond)
	e := newHibEnv(t)
	pane, _ := e.claudePane(t, CreatePaneOptions{})
	sid, _ := pane.CurrentSession()
	e.mgr.afterHibernateHook = func(p *Pane) {
		e.mgr.afterHibernateHook = nil
		if err := e.mgr.WakePane(p.ID); err != nil {
			t.Errorf("WakePane: %v", err)
		}
	}
	if err := e.mgr.HibernatePane(pane.ID); err != nil {
		t.Fatalf("HibernatePane: %v", err)
	}
	if pane.IsHibernated() {
		t.Fatal("the wake in the gap should have restarted the pane")
	}
	entry, _, _ := e.store.Get("p1", sid)
	if entry.Awake == nil || !*entry.Awake {
		t.Fatalf("Awake = %v, want true: the wake came after the hibernation", entry.Awake)
	}
}

func TestDeliverInput_ChatterDoesNotWake(t *testing.T) {
	e := newHibEnv(t)
	pane, _ := e.claudePane(t, CreatePaneOptions{})
	if err := e.mgr.HibernatePane(pane.ID); err != nil {
		t.Fatal(err)
	}
	for _, chatter := range []string{"\x1b[I", "\x1b[O", "\x1b[<0;10;5M", "\x1b[?1;2c"} {
		if err := e.mgr.DeliverInput(pane, []byte(chatter)); err != nil {
			t.Fatalf("DeliverInput(%q): %v", chatter, err)
		}
	}
	time.Sleep(300 * time.Millisecond)
	if !pane.IsHibernated() {
		t.Fatal("terminal chatter must not wake a hibernated pane")
	}
	if e.startCount(t) != 1 {
		t.Fatalf("fake claude starts = %d, want 1", e.startCount(t))
	}
}

func TestDeliverInput_QueuedInOrderDeliveredOnce(t *testing.T) {
	setWakeFlushTimeout(t, 400*time.Millisecond)
	e := newHibEnv(t)
	pane, sub := e.claudePane(t, CreatePaneOptions{})
	if err := e.mgr.HibernatePane(pane.ID); err != nil {
		t.Fatal(err)
	}
	sub.waitOutput(t, SleepingLine, 2*time.Second)
	for _, k := range []string{"a", "b", "c"} {
		if err := e.mgr.DeliverInput(pane, []byte(k)); err != nil {
			t.Fatalf("DeliverInput(%q): %v", k, err)
		}
	}
	out := sub.waitOutput(t, "abc", 5*time.Second)
	// Give a duplicate delivery time to show up, then look at everything
	// the terminal echoed after the fake claude came up.
	out += drainOutput(sub, 300*time.Millisecond)
	echoed := out[strings.LastIndex(out, "READY")+len("READY"):]
	if got := strings.TrimSpace(echoed); got != "abc" {
		t.Fatalf("input after wake = %q, want exactly \"abc\"", got)
	}
}

func TestDeliverInput_FlushesOnSessionStartEvent(t *testing.T) {
	setWakeFlushTimeout(t, 30*time.Second)
	e := newHibEnv(t)
	pane, sub := e.claudePane(t, CreatePaneOptions{})
	if err := e.mgr.HibernatePane(pane.ID); err != nil {
		t.Fatal(err)
	}
	if err := e.mgr.DeliverInput(pane, []byte("zz")); err != nil {
		t.Fatal(err)
	}
	sub.waitOutput(t, "READY", 5*time.Second)
	if early := drainOutput(sub, 500*time.Millisecond); strings.Contains(early, "zz") {
		t.Fatal("input delivered before the session-start signal")
	}
	pane.RecordEvent(events.Event{ID: events.NewID(), PaneID: pane.ID, ProjectID: "p1", Kind: events.KindSessionStart, At: time.Now()})
	sub.waitOutput(t, "zz", 2*time.Second)
}

func TestDeliverInput_QueueCapRejectsOverflow(t *testing.T) {
	setWakeFlushTimeout(t, 30*time.Second)
	e := newHibEnv(t)
	pane, _ := e.claudePane(t, CreatePaneOptions{})
	if err := e.mgr.HibernatePane(pane.ID); err != nil {
		t.Fatal(err)
	}
	big := []byte(strings.Repeat("a", 60*1024))
	if err := e.mgr.DeliverInput(pane, big); err != nil {
		t.Fatalf("first 60 KiB: %v", err)
	}
	err := e.mgr.DeliverInput(pane, []byte(strings.Repeat("b", 10*1024)))
	if !errors.Is(err, ErrWakeQueueFull) {
		t.Fatalf("overflow err = %v, want ErrWakeQueueFull", err)
	}
	pane.mu.Lock()
	queued := len(pane.wake.queue)
	pane.mu.Unlock()
	if queued != len(big) {
		t.Fatalf("queue holds %d bytes, want the first %d intact", queued, len(big))
	}
}

func TestWakePane_ConcurrentCallsSpawnOnce(t *testing.T) {
	setWakeFlushTimeout(t, 100*time.Millisecond)
	e := newHibEnv(t)
	pane, _ := e.claudePane(t, CreatePaneOptions{})
	if err := e.mgr.HibernatePane(pane.ID); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	errs := make(chan error, 10)
	for i := 0; i < 10; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			errs <- e.mgr.WakePane(pane.ID)
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatalf("WakePane: %v", err)
		}
	}
	e.waitStarts(t, 2)
	time.Sleep(200 * time.Millisecond)
	if got := e.startCount(t); got != 2 {
		t.Fatalf("fake claude starts = %d, want 2 (one create + one wake)", got)
	}
	if pane.State() != proto.PaneStateRunning {
		t.Fatalf("state = %q, want running", pane.State())
	}
}

func TestWakePane_OnRunningPaneIsNoop(t *testing.T) {
	e := newHibEnv(t)
	pane, _ := e.claudePane(t, CreatePaneOptions{})
	if err := e.mgr.WakePane(pane.ID); err != nil {
		t.Fatalf("WakePane on running pane: %v", err)
	}
	if e.startCount(t) != 1 {
		t.Fatalf("starts = %d, want 1", e.startCount(t))
	}
}

func TestWakePane_CwdGoneFailsCleanly(t *testing.T) {
	e := newHibEnv(t)
	pane, sub := e.claudePane(t, CreatePaneOptions{})
	if err := e.mgr.HibernatePane(pane.ID); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(e.projCwd); err != nil {
		t.Fatal(err)
	}
	_ = e.mgr.DeliverInput(pane, []byte("x"))
	select {
	case msg := <-sub.errCh:
		if !strings.Contains(msg, "resume") {
			t.Fatalf("error message %q should mention resume", msg)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("subscriber got no error for a failed wake")
	}
	waitState(t, pane, proto.PaneStateExited)
	_ = e.mgr.DeliverInput(pane, []byte("y"))
	time.Sleep(200 * time.Millisecond)
	if got := e.startCount(t); got != 1 {
		t.Fatalf("fake claude starts = %d, want 1 (no retry after a failed wake)", got)
	}
}

func TestHibernatePane_RefusesWorkingPane(t *testing.T) {
	e := newHibEnv(t)
	pane, _ := e.claudePane(t, CreatePaneOptions{})
	pane.RecordEvent(events.Event{ID: events.NewID(), PaneID: pane.ID, ProjectID: "p1", Kind: events.KindUserPrompt, At: time.Now()})
	if err := e.mgr.HibernatePane(pane.ID); err == nil {
		t.Fatal("HibernatePane should refuse a working pane")
	}
	if pane.State() != proto.PaneStateRunning {
		t.Fatalf("state = %q, want running", pane.State())
	}
	pane.RecordEvent(events.Event{ID: events.NewID(), PaneID: pane.ID, ProjectID: "p1", Kind: events.KindPermissionRequest, At: time.Now()})
	if err := e.mgr.HibernatePane(pane.ID); err == nil {
		t.Fatal("HibernatePane should refuse a pane waiting on a permission prompt")
	}
}

func TestHibernatePane_RefusesNonClaude(t *testing.T) {
	e := newHibEnv(t)
	shell, err := e.mgr.CreatePane("p1", proto.PaneKindShell, 80, 24)
	if err != nil {
		t.Fatal(err)
	}
	if err := e.mgr.HibernatePane(shell.ID); err == nil {
		t.Fatal("HibernatePane should refuse a shell pane")
	}
	if shell.State() != proto.PaneStateRunning {
		t.Fatalf("state = %q, want running", shell.State())
	}
}

func TestWakePane_KeepsLaunchExtras(t *testing.T) {
	setWakeFlushTimeout(t, 100*time.Millisecond)
	e := newHibEnv(t)
	pane, sub := e.claudePane(t, CreatePaneOptions{ExtraArgs: []string{"--effort", "high"}})
	if !strings.Contains(string(pane.ReplayTail(64*1024)), "--effort high") {
		t.Fatal("precondition: first launch should carry the extras")
	}
	if err := e.mgr.HibernatePane(pane.ID); err != nil {
		t.Fatal(err)
	}
	if err := e.mgr.WakePane(pane.ID); err != nil {
		t.Fatalf("WakePane: %v", err)
	}
	out := sub.waitOutput(t, "READY", 5*time.Second)
	if !strings.Contains(out, "--resume") || !strings.Contains(out, "--effort high") {
		t.Fatalf("woken pane lost its launch extras; output %q", out)
	}
}

// Review finding 1: the satellite sends a lone Ctrl+L shortly after it
// attaches to a pane whose size differs (always true for a pane restored
// asleep). That must not count as the user typing.
func TestDeliverInput_RedrawNudgeDoesNotWake(t *testing.T) {
	e := newHibEnv(t)
	pane, _ := e.claudePane(t, CreatePaneOptions{})
	if err := e.mgr.HibernatePane(pane.ID); err != nil {
		t.Fatal(err)
	}
	if err := e.mgr.DeliverInput(pane, []byte{0x0c}); err != nil {
		t.Fatalf("DeliverInput: %v", err)
	}
	time.Sleep(300 * time.Millisecond)
	if !pane.IsHibernated() {
		t.Fatal("the client's redraw nudge must not wake a hibernated pane")
	}
	if e.startCount(t) != 1 {
		t.Fatalf("fake claude starts = %d, want 1", e.startCount(t))
	}
}

// Review finding 3a: the idle check and the stop are not atomic. Input
// that lands after the sweep measured the pane must veto the stop.
func TestHibernatePaneIfQuietSince_RefusesAfterNewInput(t *testing.T) {
	e := newHibEnv(t)
	pane, _ := e.claudePane(t, CreatePaneOptions{})
	measured := time.Now()
	time.Sleep(5 * time.Millisecond)
	if err := e.mgr.DeliverInput(pane, []byte("x")); err != nil {
		t.Fatal(err)
	}
	if err := e.mgr.hibernatePaneIfQuietSince(pane.ID, measured, manualSleepRecord(time.Now())); err == nil {
		t.Fatal("a pane typed into after it was measured must not be hibernated")
	}
	if pane.State() != proto.PaneStateRunning {
		t.Fatalf("state = %q, want running", pane.State())
	}
	// With nothing newer than the measurement it goes through.
	if err := e.mgr.hibernatePaneIfQuietSince(pane.ID, time.Now(), manualSleepRecord(time.Now())); err != nil {
		t.Fatalf("quiet pane should hibernate: %v", err)
	}
}

// Review finding 3b: input typed while the child is being stopped must
// not vanish into the closed terminal; it wakes the pane once it parks.
func TestDeliverInput_DuringStopIsKeptAndWakes(t *testing.T) {
	setWakeFlushTimeout(t, 200*time.Millisecond)
	// A fake claude that shrugs off SIGTERM/SIGHUP, so stopping it takes
	// the full grace period (about 2 s) before SIGKILL.
	e := newHibEnvWith(t, "")
	slow := `trap '' TERM HUP; printf 'READY\n'; echo x >> '` + e.starts + `'; while :; do sleep 1; done`
	e.mgr.claudeCmd = []string{"/bin/sh", "-c", slow, "--"}
	pane, sub := e.claudePane(t, CreatePaneOptions{})
	// The child ignores TERM and HUP, and Kill's SIGKILL comes 2 s later in
	// a goroutine the test binary does not wait for: SIGKILL the current
	// child's group here, or it outlives the test run.
	t.Cleanup(func() {
		if pid, ok := pane.Pid(); ok {
			_ = syscall.Kill(-pid, syscall.SIGKILL)
		}
	})

	done := make(chan error, 1)
	go func() { done <- e.mgr.HibernatePane(pane.ID) }()
	time.Sleep(400 * time.Millisecond)
	if pane.IsHibernated() {
		t.Skip("child died too fast to exercise the stop window")
	}
	if err := e.mgr.DeliverInput(pane, []byte("zq")); err != nil {
		t.Fatalf("DeliverInput during stop: %v", err)
	}
	if err := <-done; err != nil {
		t.Fatalf("HibernatePane: %v", err)
	}
	e.waitStarts(t, 2)
	waitState(t, pane, proto.PaneStateRunning)
	sub.waitOutput(t, "zq", 5*time.Second)
}
