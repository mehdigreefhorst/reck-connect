package pty

import (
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

func TestHibernateSweep_SkipsPaneWithChild(t *testing.T) {
	e := newHibEnvWith(t, "sleep 60 & ")
	e.mgr.hibernateAfter = testHibernateAfter
	withMemory(e.mgr, lowMemory)
	a, _ := e.claudePane(t, CreatePaneOptions{})
	if n := e.mgr.hibernateSweep(time.Now()); n != 0 {
		t.Fatalf("sweep hibernated %d panes, want 0", n)
	}
	if a.State() != proto.PaneStateRunning {
		t.Fatal("a pane with a child process must not be hibernated")
	}
}

func TestHibernateSweep_SkipsKeepAwake(t *testing.T) {
	e := newHibEnv(t)
	e.mgr.hibernateAfter = testHibernateAfter
	withMemory(e.mgr, lowMemory)
	a, _ := e.claudePane(t, CreatePaneOptions{})
	if err := e.mgr.SetPaneKeepAwake("p1", a.ID, true); err != nil {
		t.Fatal(err)
	}
	if n := e.mgr.hibernateSweep(time.Now()); n != 0 {
		t.Fatalf("sweep hibernated %d panes, want 0", n)
	}
	if a.State() != proto.PaneStateRunning {
		t.Fatal("a keep-awake pane must not be hibernated")
	}
}

func TestHibernateSweep_SkipsShellPanes(t *testing.T) {
	e := newHibEnv(t)
	e.mgr.hibernateAfter = testHibernateAfter
	withMemory(e.mgr, lowMemory)
	shell, err := e.mgr.CreatePane("p1", proto.PaneKindShell, 80, 24)
	if err != nil {
		t.Fatal(err)
	}
	if n := e.mgr.hibernateSweep(time.Now()); n != 0 {
		t.Fatalf("sweep hibernated %d panes, want 0", n)
	}
	if shell.State() != proto.PaneStateRunning {
		t.Fatal("shell panes never hibernate")
	}
}

func TestHibernateSweep_DisabledWhenZero(t *testing.T) {
	e := newHibEnv(t)
	withMemory(e.mgr, lowMemory)
	a, _ := e.claudePane(t, CreatePaneOptions{})
	if n := e.mgr.hibernateSweep(time.Now().Add(1000 * time.Hour)); n != 0 {
		t.Fatalf("sweep hibernated %d panes with the feature off, want 0", n)
	}
	if a.State() != proto.PaneStateRunning {
		t.Fatal("pane should still be running")
	}
}
