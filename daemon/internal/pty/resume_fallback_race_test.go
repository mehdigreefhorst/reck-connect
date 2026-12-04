package pty

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/rudie-verweij/reck-connect/daemon/internal/agent"
	"github.com/rudie-verweij/reck-connect/proto"
)

// Races between the resume fallback and a Kill or a sleep (issue #233
// review). The first child exits 3 at once while a grandchild keeps the
// tty open for a moment, so the retry waits on the old read loop; a hook
// holds the retry at a chosen stage.

type racePane struct {
	p      *Pane
	marker string
	stage  chan string
	resume chan struct{}
}

func newRacePane(t *testing.T, holdAt string) *racePane {
	return newRacePaneWith(t, holdAt, "sleep 0.5 & exit 3")
}

func newRacePaneWith(t *testing.T, holdAt, first string) *racePane {
	t.Helper()
	setResumeEarlyExitWindow(t, 3*time.Second)
	dir := t.TempDir()
	r := &racePane{
		p:      New("p1", proto.PaneKindClaude),
		marker: filepath.Join(dir, "fallback-started"),
		stage:  make(chan string, 4),
		resume: make(chan struct{}),
	}
	r.p.retryHook = func(stage string) {
		if stage == holdAt {
			r.stage <- stage
			<-r.resume
		}
	}
	plan := agent.SpawnPlan{
		FallbackArgv:    []string{"/bin/sh", "-c", "echo x > '" + r.marker + "'; exec sleep 30"},
		SessionOverride: []string{"--model", "claude-BADMODEL-1"},
	}
	r.p.armResumeFallback(plan, dir, nil)
	if err := r.p.Start([]string{"/bin/sh", "-c", first}, dir, 80, 24, nil); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { r.p.Kill(); r.p.WaitForExit(2 * time.Second) })
	select {
	case <-r.stage:
	case <-time.After(5 * time.Second):
		t.Fatalf("retry never reached %q", holdAt)
	}
	return r
}

func (r *racePane) fallbackStarted() bool {
	_, err := os.Stat(r.marker)
	return err == nil
}

// H1: a Kill after the retry was taken, before the fallback starts, wins:
// the pane exits and no fallback process is left behind.
func TestResumeFallback_KillAfterTakeStopsTheRetry(t *testing.T) {
	r := newRacePane(t, "taken")
	r.p.Kill()
	close(r.resume)
	if !r.p.WaitForExit(5 * time.Second) {
		t.Fatal("a killed pane must exit")
	}
	time.Sleep(300 * time.Millisecond)
	if r.fallbackStarted() {
		t.Fatal("the fallback started after a Kill")
	}
	if r.p.State() != proto.PaneStateExited {
		t.Fatalf("state = %q, want exited", r.p.State())
	}
}

// H1: a Kill that lands just before the fallback's Cmd is published finds
// nothing to signal; the retry must notice and stop the new child itself.
func TestResumeFallback_KillBeforeStartPublishesStopsTheNewChild(t *testing.T) {
	r := newRacePane(t, "beforeStart")
	r.p.Kill()
	close(r.resume)
	if !r.p.WaitForExit(5 * time.Second) {
		t.Fatal("a killed pane must exit")
	}
	r.p.mu.Lock()
	cmd := r.p.Cmd
	r.p.mu.Unlock()
	if cmd != nil && cmd.Process != nil {
		deadline := time.Now().Add(3 * time.Second)
		for syscall.Kill(cmd.Process.Pid, 0) == nil && time.Now().Before(deadline) {
			time.Sleep(20 * time.Millisecond)
		}
		if syscall.Kill(cmd.Process.Pid, 0) == nil {
			t.Fatal("the fallback child outlived the Kill")
		}
	}
}

// M1: a sleep requested during the retry is refused, and the pane ends
// up running the fallback, not half asleep.
func TestResumeFallback_HibernateDuringRetryIsRefused(t *testing.T) {
	r := newRacePane(t, "taken")
	if err := r.p.Hibernate(time.Second); err == nil {
		t.Fatal("hibernate during a retry must be refused")
	}
	close(r.resume)
	deadline := time.Now().Add(5 * time.Second)
	for !r.fallbackStarted() && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if !r.fallbackStarted() {
		t.Fatal("fallback did not start")
	}
	r.p.mu.Lock()
	hib, state := r.p.hibernating, r.p.state
	r.p.mu.Unlock()
	if hib || state != proto.PaneStateRunning {
		t.Fatalf("hibernating=%v state=%q, want running and not going to sleep", hib, state)
	}
}

// L3: viewers get no read error for the tty the retry closed. On macOS the
// read loop ends as soon as the leader exits, so the late close is driven
// directly: a read loop on a pipe whose read end is closed under it, as
// the retry does after its 1s wait times out (Linux, a grandchild holding
// the tty).
func TestResumeFallback_NoSpuriousReadError(t *testing.T) {
	p := New("p1", proto.PaneKindClaude)
	errCh := make(chan string, 8)
	p.Subscribe(make(chan []byte, 64), make(chan proto.Stoplight, 8), make(chan int, 1), errCh)
	rd, wr, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer wr.Close()
	p.mu.Lock()
	p.Tty = rd
	p.mu.Unlock()
	done := make(chan struct{})
	go p.readLoop(rd, done)
	// What finalizeExit does when it takes the retry: the pane lets go of
	// the old tty, then the retry closes it.
	p.mu.Lock()
	p.Tty, p.retrying = nil, true
	p.mu.Unlock()
	time.Sleep(50 * time.Millisecond)
	_ = rd.Close()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("read loop did not end")
	}
	select {
	case msg := <-errCh:
		t.Fatalf("viewer got a read error: %q", msg)
	case <-time.After(100 * time.Millisecond):
	}
}
