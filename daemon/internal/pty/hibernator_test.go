package pty

import (
	"os"
	"testing"
	"time"

	"github.com/rudie-verweij/reck-connect/daemon/internal/sessions"
	"github.com/rudie-verweij/reck-connect/proto"
)

const testHibernateAfter = 75 * time.Minute

func transcriptPathFor(t *testing.T, e *hibEnv, p *Pane) string {
	t.Helper()
	sid, _ := p.CurrentSession()
	path, ok := sessions.FindTranscript(e.mgr.claudeProjectsDirOrDefault(), e.projCwd, sid)
	if !ok {
		t.Fatalf("no transcript for session %s", sid)
	}
	return path
}

func TestHibernateSweep_HibernatesOnlyQuietIdlePanes(t *testing.T) {
	e := newHibEnv(t)
	e.mgr.hibernateAfter = testHibernateAfter
	a, _ := e.claudePane(t, CreatePaneOptions{})
	b, _ := e.claudePane(t, CreatePaneOptions{})
	c, _ := e.claudePane(t, CreatePaneOptions{})

	// The sweep runs "76 minutes from now": every pane was started 76
	// minutes before that, so A qualifies with nothing else set.
	sweepAt := time.Now().Add(76 * time.Minute)
	recent := sweepAt.Add(-10 * time.Minute)

	// A's transcript is old.
	old := time.Now().Add(-80 * time.Minute)
	if err := os.Chtimes(transcriptPathFor(t, e, a), old, old); err != nil {
		t.Fatal(err)
	}
	// B: old transcript, but the user typed 10 minutes before the sweep.
	if err := os.Chtimes(transcriptPathFor(t, e, b), old, old); err != nil {
		t.Fatal(err)
	}
	b.mu.Lock()
	b.lastInputAt = recent
	b.mu.Unlock()
	// C: no input, but its transcript was written 10 minutes before.
	if err := os.Chtimes(transcriptPathFor(t, e, c), recent, recent); err != nil {
		t.Fatal(err)
	}

	if n := e.mgr.hibernateSweep(sweepAt); n != 1 {
		t.Fatalf("sweep hibernated %d panes, want 1", n)
	}
	if !a.IsHibernated() {
		t.Error("A (quiet for 76 minutes) should be hibernated")
	}
	if b.State() != proto.PaneStateRunning {
		t.Error("B (typed into 10 minutes ago) should still be running")
	}
	if c.State() != proto.PaneStateRunning {
		t.Error("C (transcript written 10 minutes ago) should still be running")
	}
}

func TestHibernateSweep_NotBeforeThreshold(t *testing.T) {
	e := newHibEnv(t)
	e.mgr.hibernateAfter = testHibernateAfter
	a, _ := e.claudePane(t, CreatePaneOptions{})
	old := time.Now().Add(-80 * time.Minute)
	if err := os.Chtimes(transcriptPathFor(t, e, a), old, old); err != nil {
		t.Fatal(err)
	}
	// Started seconds ago: 74 minutes from now is still too early.
	if n := e.mgr.hibernateSweep(time.Now().Add(74 * time.Minute)); n != 0 {
		t.Fatalf("sweep hibernated %d panes, want 0", n)
	}
	if a.State() != proto.PaneStateRunning {
		t.Fatal("pane should still be running")
	}
}

func TestHibernateSweep_SkipsPaneWithChild(t *testing.T) {
	e := newHibEnvWith(t, "sleep 60 & ")
	e.mgr.hibernateAfter = testHibernateAfter
	a, _ := e.claudePane(t, CreatePaneOptions{})
	if n := e.mgr.hibernateSweep(time.Now().Add(76 * time.Minute)); n != 0 {
		t.Fatalf("sweep hibernated %d panes, want 0", n)
	}
	if a.State() != proto.PaneStateRunning {
		t.Fatal("a pane with a child process must not be hibernated")
	}
}

func TestHibernateSweep_SkipsKeepAwake(t *testing.T) {
	e := newHibEnv(t)
	e.mgr.hibernateAfter = testHibernateAfter
	a, _ := e.claudePane(t, CreatePaneOptions{})
	if err := e.mgr.SetPaneKeepAwake("p1", a.ID, true); err != nil {
		t.Fatal(err)
	}
	if n := e.mgr.hibernateSweep(time.Now().Add(76 * time.Minute)); n != 0 {
		t.Fatalf("sweep hibernated %d panes, want 0", n)
	}
	if a.State() != proto.PaneStateRunning {
		t.Fatal("a keep-awake pane must not be hibernated")
	}
}

func TestHibernateSweep_SkipsShellPanes(t *testing.T) {
	e := newHibEnv(t)
	e.mgr.hibernateAfter = testHibernateAfter
	shell, err := e.mgr.CreatePane("p1", proto.PaneKindShell, 80, 24)
	if err != nil {
		t.Fatal(err)
	}
	if n := e.mgr.hibernateSweep(time.Now().Add(76 * time.Minute)); n != 0 {
		t.Fatalf("sweep hibernated %d panes, want 0", n)
	}
	if shell.State() != proto.PaneStateRunning {
		t.Fatal("shell panes never hibernate")
	}
}

func TestHibernateSweep_DisabledWhenZero(t *testing.T) {
	e := newHibEnv(t)
	a, _ := e.claudePane(t, CreatePaneOptions{})
	if n := e.mgr.hibernateSweep(time.Now().Add(1000 * time.Hour)); n != 0 {
		t.Fatalf("sweep hibernated %d panes with the feature off, want 0", n)
	}
	if a.State() != proto.PaneStateRunning {
		t.Fatal("pane should still be running")
	}
}
