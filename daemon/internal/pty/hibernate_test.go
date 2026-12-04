package pty

import (
	"bytes"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/rudie-verweij/reck-connect/proto"
)

// hibSub is a subscriber with roomy channels so tests can inspect
// everything a websocket client would have been sent.
type hibSub struct {
	output chan []byte
	status chan proto.Stoplight
	exit   chan int
	errCh  chan string
}

func subscribeForTest(p *Pane) *hibSub {
	s := &hibSub{
		output: make(chan []byte, 256),
		status: make(chan proto.Stoplight, 16),
		exit:   make(chan int, 1),
		errCh:  make(chan string, 4),
	}
	p.Subscribe(s.output, s.status, s.exit, s.errCh)
	return s
}

// waitOutput drains the subscriber's output until it has seen want.
func (s *hibSub) waitOutput(t *testing.T, want string, d time.Duration) string {
	t.Helper()
	var got bytes.Buffer
	deadline := time.After(d)
	for {
		if strings.Contains(got.String(), want) {
			return got.String()
		}
		select {
		case b := <-s.output:
			got.Write(b)
		case <-deadline:
			t.Fatalf("output never contained %q; got %q", want, got.String())
		}
	}
}

func spawnShForTest(t *testing.T, script string) *Pane {
	t.Helper()
	p, err := Spawn("proj", proto.PaneKindShell, []string{"sh", "-c", script}, t.TempDir(), 80, 24, nil)
	if err != nil {
		t.Fatalf("spawn: %v", err)
	}
	t.Cleanup(p.Kill)
	return p
}

func TestHibernate_KeepsSubscribersAndSendsNoExit(t *testing.T) {
	p := spawnShForTest(t, "cat")
	s := subscribeForTest(p)

	if err := p.Hibernate(5 * time.Second); err != nil {
		t.Fatalf("Hibernate: %v", err)
	}
	if got := p.State(); got != proto.PaneStateHibernated {
		t.Fatalf("state = %q, want hibernated", got)
	}
	if p.IsStarted() {
		t.Fatal("IsStarted should be false while hibernated")
	}
	if !p.IsHibernated() {
		t.Fatal("IsHibernated should be true")
	}
	out := s.waitOutput(t, SleepingLine, 2*time.Second)
	if !strings.Contains(out, "\x1b[?1004l") {
		t.Fatalf("banner should switch off focus reporting; got %q", out)
	}
	select {
	case code := <-s.exit:
		t.Fatalf("subscriber got exit %d; hibernating must not send exit", code)
	case <-time.After(200 * time.Millisecond):
	}
	if !bytes.Contains(p.ReplayTail(4096), []byte(SleepingLine)) {
		t.Fatal("replay buffer should hold the sleeping line")
	}
	select {
	case msg := <-s.errCh:
		t.Fatalf("hibernating must not surface a terminal error; got %q", msg)
	default:
	}
	info := p.Info()
	if info.Pid != nil {
		t.Fatalf("Info().Pid = %d, want nil", *info.Pid)
	}
	if info.Stoplight != proto.StoplightGray {
		t.Fatalf("stoplight = %q, want gray", info.Stoplight)
	}
	if _, ok := p.Pid(); ok {
		t.Fatal("Pid() should report no process while hibernated")
	}
}

func TestHibernate_DoesNotRunCleanupOrOnExit(t *testing.T) {
	p := spawnShForTest(t, "cat")
	var cleanups, exits atomic.Int32
	p.AddCleanup(func() { cleanups.Add(1) })
	p.OnExit(func(string) { exits.Add(1) })

	if err := p.Hibernate(5 * time.Second); err != nil {
		t.Fatalf("Hibernate: %v", err)
	}
	time.Sleep(100 * time.Millisecond)
	if cleanups.Load() != 0 || exits.Load() != 0 {
		t.Fatalf("after hibernate cleanups=%d exits=%d, want 0/0", cleanups.Load(), exits.Load())
	}
	p.Kill()
	if cleanups.Load() != 1 || exits.Load() != 1 {
		t.Fatalf("after kill cleanups=%d exits=%d, want 1/1", cleanups.Load(), exits.Load())
	}
}

func TestRestart_ResumesOutputToSameSubscriber(t *testing.T) {
	p := spawnShForTest(t, "cat")
	id := p.ID
	s := subscribeForTest(p)
	if err := p.Hibernate(5 * time.Second); err != nil {
		t.Fatalf("Hibernate: %v", err)
	}
	before := time.Now()
	if err := p.Restart([]string{"sh", "-c", "echo woke; cat"}, t.TempDir(), nil); err != nil {
		t.Fatalf("Restart: %v", err)
	}
	if got := p.State(); got != proto.PaneStateRunning {
		t.Fatalf("state = %q, want running", got)
	}
	s.waitOutput(t, "woke", 3*time.Second)
	if p.StartedAt().Before(before) {
		t.Fatalf("StartedAt %v should be after restart %v", p.StartedAt(), before)
	}
	if p.ID != id {
		t.Fatalf("pane id changed: %s -> %s", id, p.ID)
	}
	if _, ok := p.Pid(); !ok {
		t.Fatal("Pid() should report the new process")
	}
}

func TestRestart_RejectsRunningPane(t *testing.T) {
	p := spawnShForTest(t, "cat")
	if err := p.Restart([]string{"sh", "-c", "cat"}, t.TempDir(), nil); err == nil {
		t.Fatal("Restart on a running pane should fail")
	}
	if got := p.State(); got != proto.PaneStateRunning {
		t.Fatalf("state = %q, want running", got)
	}
}

func TestHibernate_RejectsHibernatedPane(t *testing.T) {
	p := NewDormant("proj", proto.PaneKindClaude)
	if err := p.Hibernate(time.Second); err == nil {
		t.Fatal("Hibernate on a hibernated pane should fail")
	}
}

func TestWrite_OnHibernatedReturnsErrPaneHibernated(t *testing.T) {
	p := spawnShForTest(t, "cat")
	if err := p.Hibernate(5 * time.Second); err != nil {
		t.Fatalf("Hibernate: %v", err)
	}
	if err := p.Write([]byte("x")); !errors.Is(err, ErrPaneHibernated) {
		t.Fatalf("Write err = %v, want ErrPaneHibernated", err)
	}
}

func TestResize_OnHibernatedIsStoredForRestart(t *testing.T) {
	p := spawnShForTest(t, "cat")
	s := subscribeForTest(p)
	if err := p.Hibernate(5 * time.Second); err != nil {
		t.Fatalf("Hibernate: %v", err)
	}
	if err := p.Resize(120, 40); err != nil {
		t.Fatalf("Resize while hibernated: %v", err)
	}
	if err := p.Restart([]string{"sh", "-c", "stty size; cat"}, t.TempDir(), nil); err != nil {
		t.Fatalf("Restart: %v", err)
	}
	s.waitOutput(t, "40 120", 3*time.Second)
}

func TestDormant_WaitForExitReturnsImmediately(t *testing.T) {
	p := NewDormant("proj", proto.PaneKindClaude)
	if got := p.State(); got != proto.PaneStateHibernated {
		t.Fatalf("state = %q, want hibernated", got)
	}
	if !bytes.Contains(p.ReplayTail(4096), []byte(SleepingLine)) {
		t.Fatal("dormant pane's replay should hold the sleeping line")
	}
	start := time.Now()
	if !p.WaitForExit(5 * time.Second) {
		t.Fatal("WaitForExit on a dormant pane should report true")
	}
	if d := time.Since(start); d > 100*time.Millisecond {
		t.Fatalf("WaitForExit took %v on a dormant pane", d)
	}
}

func TestDormant_RestartStartsChild(t *testing.T) {
	p := NewDormant("proj", proto.PaneKindClaude)
	t.Cleanup(p.Kill)
	s := subscribeForTest(p)
	if err := p.Restart([]string{"sh", "-c", "stty size; cat"}, t.TempDir(), nil); err != nil {
		t.Fatalf("Restart: %v", err)
	}
	s.waitOutput(t, "24 80", 3*time.Second)
}

func TestKill_OnHibernatedRunsCleanupAndNotifiesExit(t *testing.T) {
	p := spawnShForTest(t, "cat")
	s := subscribeForTest(p)
	var cleanups atomic.Int32
	p.AddCleanup(func() { cleanups.Add(1) })
	if err := p.Hibernate(5 * time.Second); err != nil {
		t.Fatalf("Hibernate: %v", err)
	}
	p.Kill()
	select {
	case <-s.exit:
	case <-time.After(time.Second):
		t.Fatal("subscriber should get exit when a hibernated pane is killed")
	}
	if got := p.State(); got != proto.PaneStateExited {
		t.Fatalf("state = %q, want exited", got)
	}
	if cleanups.Load() != 1 {
		t.Fatalf("cleanups = %d, want 1", cleanups.Load())
	}
}

func TestFailWake_ExitsWithError(t *testing.T) {
	p := NewDormant("proj", proto.PaneKindClaude)
	s := subscribeForTest(p)
	p.FailWake("resume failed: boom")
	select {
	case msg := <-s.errCh:
		if msg != "resume failed: boom" {
			t.Fatalf("err msg = %q", msg)
		}
	case <-time.After(time.Second):
		t.Fatal("no error delivered")
	}
	select {
	case code := <-s.exit:
		if code != -1 {
			t.Fatalf("exit code = %d, want -1", code)
		}
	case <-time.After(time.Second):
		t.Fatal("no exit delivered")
	}
	if got := p.State(); got != proto.PaneStateExited {
		t.Fatalf("state = %q, want exited", got)
	}
}

func TestWrite_UpdatesLastInputAt(t *testing.T) {
	p := spawnShForTest(t, "cat")
	if !p.LastInputAt().IsZero() {
		t.Fatalf("LastInputAt should start zero, got %v", p.LastInputAt())
	}
	before := time.Now()
	if err := p.Write([]byte("x")); err != nil {
		t.Fatalf("Write: %v", err)
	}
	if p.LastInputAt().Before(before) {
		t.Fatalf("LastInputAt %v not updated", p.LastInputAt())
	}
}

// A pane whose process group cannot be signalled safely must be left
// running and usable, not half-stopped: the stop is refused before the
// terminal is closed or the pane is marked as going to sleep.
func TestHibernate_RefusesBeforeTouchingPaneWhenGroupCannotBeKilled(t *testing.T) {
	skipOnHolderSuite(t, "the getpgid safety check belongs to the daemon-held pty; a holder stops its own session")
	p := spawnShForTest(t, "cat")
	s := subscribeForTest(p)
	orig := getpgid
	getpgid = func(pid int) (int, error) { return pid + 1, nil }
	err := p.Hibernate(2 * time.Second)
	getpgid = orig
	if err == nil {
		t.Fatal("Hibernate should refuse a pane whose group cannot be killed")
	}
	if got := p.State(); got != proto.PaneStateRunning {
		t.Fatalf("state = %q, want running", got)
	}
	if werr := p.Write([]byte("still-alive\n")); werr != nil {
		t.Fatalf("pane should still take input: %v", werr)
	}
	s.waitOutput(t, "still-alive", 3*time.Second)
	// And it can be hibernated normally afterwards.
	if err := p.Hibernate(5 * time.Second); err != nil {
		t.Fatalf("later Hibernate: %v", err)
	}
}
