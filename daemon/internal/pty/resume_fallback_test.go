package pty

import (
	"strings"
	"testing"
	"time"

	"github.com/rudie-verweij/reck-connect/proto"
)

// M2 (issue #233): a resume launched with a transcript-derived model or
// effort that exits at once is retried once with the plain launch flags.

func badModelTranscript() string {
	return `{"type":"assistant","requestedModel":"claude-BADMODEL-1","effort":"high","message":{"model":"claude-BADMODEL-1"}}` + "\n"
}

func newBadModelEnv(t *testing.T) *hibEnv {
	t.Helper()
	setResumeEarlyExitWindow(t, 3*time.Second)
	return newHibEnvWith(t, `case "$*" in *BADMODEL*) exit 1;; esac; `)
}

func waitRunning(t *testing.T, p *Pane, argvHas string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if strings.Contains(strings.Join(p.LaunchArgv(), " "), argvHas) && p.State() == proto.PaneStateRunning {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("pane state %q argv %q, want running with %q", p.State(), p.LaunchArgv(), argvHas)
}

func TestWake_FallsBackToLaunchFlagsWhenSessionModelExitsAtOnce(t *testing.T) {
	setWakeFlushTimeout(t, 200*time.Millisecond)
	e := newBadModelEnv(t)
	pane, _ := e.claudePane(t, CreatePaneOptions{ExtraArgs: defaultModelFlags})
	sid, _ := pane.CurrentSession()
	writeTranscriptBody(t, e.projCwd, sid, badModelTranscript())
	if err := e.mgr.HibernatePane(pane.ID); err != nil {
		t.Fatal(err)
	}
	if err := e.mgr.WakePane(pane.ID); err != nil {
		t.Fatal(err)
	}
	waitRunning(t, pane, "--model opus")
	if strings.Contains(strings.Join(argsAfterScript(pane.LaunchArgv()), " "), "BADMODEL") {
		t.Fatalf("fallback still carries the session model: %q", pane.LaunchArgv())
	}
	if !hasFlag(pane.LaunchArgv(), "--resume") {
		t.Fatalf("fallback must still resume: %q", pane.LaunchArgv())
	}
}

func TestResume_FallsBackToLaunchFlagsWhenSessionModelExitsAtOnce(t *testing.T) {
	e := newBadModelEnv(t)
	pane, _ := e.claudePane(t, CreatePaneOptions{ExtraArgs: defaultModelFlags})
	sid, _ := pane.CurrentSession()
	if err := e.mgr.DeletePane("p1", pane.ID); err != nil {
		t.Fatal(err)
	}
	writeTranscriptBody(t, e.projCwd, sid, badModelTranscript())
	p, err := e.mgr.CreatePaneWith("p1", proto.PaneKindClaude, 80, 24, CreatePaneOptions{
		ResumeSessionID: sid,
		ExtraArgs:       defaultModelFlags,
	})
	if err != nil {
		t.Fatal(err)
	}
	waitRunning(t, p, "--model opus")
	if got, _ := p.CurrentSession(); got != sid {
		t.Fatalf("session = %s, want %s", got, sid)
	}
}

// Only one retry: when the plain flags fail too, the pane ends.
func TestResume_FallbackIsTriedOnce(t *testing.T) {
	e := newBadModelEnv(t)
	pane, _ := e.claudePane(t, CreatePaneOptions{ExtraArgs: defaultModelFlags})
	sid, _ := pane.CurrentSession()
	if err := e.mgr.DeletePane("p1", pane.ID); err != nil {
		t.Fatal(err)
	}
	writeTranscriptBody(t, e.projCwd, sid, badModelTranscript())
	before := e.startCount(t)
	p, err := e.mgr.CreatePaneWith("p1", proto.PaneKindClaude, 80, 24, CreatePaneOptions{
		ResumeSessionID: sid,
		ExtraArgs:       []string{"--model", "BADMODEL-too", "--effort", "medium"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if !p.WaitForExit(5 * time.Second) {
		t.Fatal("the pane must end when the fallback fails too")
	}
	if n := e.startCount(t); n != before {
		t.Fatalf("no start may get past the fake: %d", n-before)
	}
}

// A deliberate kill inside the window is not retried.
func TestResume_KillIsNotRetried(t *testing.T) {
	e := newBadModelEnv(t)
	pane, _ := e.claudePane(t, CreatePaneOptions{ExtraArgs: defaultModelFlags})
	sid, _ := pane.CurrentSession()
	if err := e.mgr.DeletePane("p1", pane.ID); err != nil {
		t.Fatal(err)
	}
	writeTranscriptBody(t, e.projCwd, sid, fableTranscript())
	before := e.startCount(t)
	p, err := e.mgr.CreatePaneWith("p1", proto.PaneKindClaude, 80, 24, CreatePaneOptions{
		ResumeSessionID: sid,
		ExtraArgs:       defaultModelFlags,
	})
	if err != nil {
		t.Fatal(err)
	}
	e.waitStarts(t, before+1)
	p.Kill()
	if !p.WaitForExit(5 * time.Second) {
		t.Fatal("killed pane must exit")
	}
	time.Sleep(300 * time.Millisecond)
	if n := e.startCount(t); n != before+1 {
		t.Fatalf("starts = %d, want %d: a kill must not be retried", n, before+1)
	}
}

func setResumeEarlyExitWindow(t *testing.T, d time.Duration) {
	t.Helper()
	prev := resumeEarlyExitNanos.Swap(int64(d))
	t.Cleanup(func() { resumeEarlyExitNanos.Store(prev) })
}

// argsAfterScript drops the fake claude's own `sh -c <script> --` prefix,
// whose script text mentions BADMODEL.
func argsAfterScript(argv []string) []string {
	for i, a := range argv {
		if a == "--" {
			return argv[i+1:]
		}
	}
	return argv
}
