package pty

import (
	"strings"
	"testing"
)

// A sleeping pane has no running command; ResumeArgv rebuilds the one
// waking it would run, recorded launch extras included.
func TestResumeArgv_SleepingPane(t *testing.T) {
	e := newHibEnv(t)
	pane, _ := e.claudePane(t, CreatePaneOptions{ExtraArgs: []string{"--effort", "high"}})
	if err := e.mgr.HibernatePane(pane.ID); err != nil {
		t.Fatal(err)
	}
	if len(pane.LaunchArgv()) != 0 {
		t.Fatal("precondition: a sleeping pane has no launch argv")
	}
	sid, _ := pane.CurrentSession()
	argv, cwd, err := e.mgr.ResumeArgv("p1", sid)
	if err != nil {
		t.Fatal(err)
	}
	got := strings.Join(argv, " ")
	if !strings.Contains(got, "--resume "+sid) || !strings.Contains(got, "--effort high") || cwd == "" {
		t.Fatalf("argv %q cwd %q", got, cwd)
	}
}

// A closed chat is only a session row; it resumes the same way.
func TestResumeArgv_ClosedChat(t *testing.T) {
	e := newHibEnv(t)
	pane, _ := e.claudePane(t, CreatePaneOptions{ExtraArgs: []string{"--effort", "high"}})
	sid, _ := pane.CurrentSession()
	if err := e.mgr.DeletePane("p1", pane.ID); err != nil {
		t.Fatal(err)
	}
	if _, ok := e.mgr.PaneByID(pane.ID); ok {
		t.Fatal("precondition: pane gone")
	}
	argv, _, err := e.mgr.ResumeArgv("p1", sid)
	if err != nil {
		t.Fatal(err)
	}
	got := strings.Join(argv, " ")
	if !strings.Contains(got, "--resume "+sid) || !strings.Contains(got, "--effort high") {
		t.Fatalf("argv %q", got)
	}
	if _, _, err := e.mgr.ResumeArgv("p1", "no-such-session"); err == nil {
		t.Fatal("unknown session: want an error")
	}
}
