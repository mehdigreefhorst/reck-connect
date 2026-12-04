package pty

import (
	"strings"
	"testing"
	"time"

	"github.com/rudie-verweij/reck-connect/daemon/internal/sessions"
	"github.com/rudie-verweij/reck-connect/proto"
)

// Issue #233: every resume of a Claude session launches with the model and
// effort the session last ran with, not the shared launch defaults.

var defaultModelFlags = []string{"--model", "opus", "--remote-control", "--effort", "medium"}

func fableTranscript() string {
	return `{"type":"assistant","requestedModel":"claude-opus-5-5","effort":"medium","message":{"model":"claude-opus-5-5"}}` + "\n" +
		`{"type":"user","message":{"role":"user","content":"hi"}}` + "\n" +
		`{"type":"assistant","requestedModel":"claude-fable-5-2","effort":"high","message":{"model":"claude-fable-5-2"}}` + "\n"
}

func flagValues(argv []string, flag string) []string {
	var out []string
	for i := 0; i+1 < len(argv); i++ {
		if argv[i] == flag {
			out = append(out, argv[i+1])
		}
	}
	return out
}

func assertModelEffort(t *testing.T, argv []string, model, effort string) {
	t.Helper()
	if got := flagValues(argv, "--model"); len(got) != 1 || got[0] != model {
		t.Errorf("--model values = %q, want exactly [%s]; argv %q", got, model, argv)
	}
	if got := flagValues(argv, "--effort"); len(got) != 1 || got[0] != effort {
		t.Errorf("--effort values = %q, want exactly [%s]; argv %q", got, effort, argv)
	}
	if !hasFlag(argv, "--remote-control") {
		t.Errorf("other launch flags lost: %q", argv)
	}
}

func TestWake_ResumesWithSessionsLastModel(t *testing.T) {
	setWakeFlushTimeout(t, 200*time.Millisecond)
	e := newHibEnv(t)
	pane, _ := e.claudePane(t, CreatePaneOptions{ExtraArgs: defaultModelFlags})
	sid, _ := pane.CurrentSession()
	writeTranscriptBody(t, e.projCwd, sid, fableTranscript())
	if err := e.mgr.HibernatePane(pane.ID); err != nil {
		t.Fatal(err)
	}
	if err := e.mgr.WakePane(pane.ID); err != nil {
		t.Fatal(err)
	}
	assertModelEffort(t, pane.LaunchArgv(), "claude-fable-5-2", "high")

	// The row still records the launch flags, not the override: the next
	// resume reads the transcript again.
	entry, _, _ := e.store.Get("p1", sid)
	if entry.Launch == nil || strings.Join(entry.Launch.ExtraArgs, " ") != strings.Join(defaultModelFlags, " ") {
		t.Errorf("recorded launch = %+v", entry.Launch)
	}
}

func TestResumeArgv_UsesSessionsLastModel(t *testing.T) {
	e := newHibEnv(t)
	pane, _ := e.claudePane(t, CreatePaneOptions{ExtraArgs: defaultModelFlags})
	sid, _ := pane.CurrentSession()
	writeTranscriptBody(t, e.projCwd, sid, fableTranscript())
	argv, _, err := e.mgr.ResumeArgv("p1", sid)
	if err != nil {
		t.Fatal(err)
	}
	assertModelEffort(t, argv, "claude-fable-5-2", "high")
}

func TestRestoreOrphans_ResumesWithSessionsLastModel(t *testing.T) {
	mgr, store, cwd := newLaunchTestManager(t)
	id := sessions.NewUUID()
	writeTranscriptBody(t, cwd, id, fableTranscript())
	launch := &sessions.LaunchSpec{ExtraArgs: defaultModelFlags}
	if err := store.Upsert("p1", orphanClaudeRow(id, cwd, launch, time.Now().UTC())); err != nil {
		t.Fatal(err)
	}
	if r := mgr.RestoreOrphans(80, 24); r.Restored != 1 {
		t.Fatalf("Restored = %d, want 1 (%+v)", r.Restored, r)
	}
	live := mgr.PanesInProject("p1")
	if len(live) != 1 {
		t.Fatalf("live panes = %d", len(live))
	}
	assertModelEffort(t, argvOf(t, live[0]), "claude-fable-5-2", "high")
}

func TestCreatePane_ClientResumeUsesSessionsLastModel(t *testing.T) {
	mgr, store, cwd := newLaunchTestManager(t)
	id := sessions.NewUUID()
	writeTranscriptBody(t, cwd, id, fableTranscript())
	if err := store.Upsert("p1", orphanClaudeRow(id, cwd, nil, time.Now().UTC())); err != nil {
		t.Fatal(err)
	}
	p, err := mgr.CreatePaneWith("p1", proto.PaneKindClaude, 80, 24, CreatePaneOptions{
		ResumeSessionID: id,
		ExtraArgs:       defaultModelFlags,
	})
	if err != nil {
		t.Fatal(err)
	}
	assertModelEffort(t, argvOf(t, p), "claude-fable-5-2", "high")
}

// An explicitly pinned flag (an orchestrator's own model) beats the
// transcript; the unpinned one still follows the session. The pins are
// recorded so a later wake keeps them too.
func TestCreatePane_PinnedFlagsBeatSessionsLastModel(t *testing.T) {
	mgr, store, cwd := newLaunchTestManager(t)
	id := sessions.NewUUID()
	writeTranscriptBody(t, cwd, id, fableTranscript())
	if err := store.Upsert("p1", orphanClaudeRow(id, cwd, nil, time.Now().UTC())); err != nil {
		t.Fatal(err)
	}
	p, err := mgr.CreatePaneWith("p1", proto.PaneKindClaude, 80, 24, CreatePaneOptions{
		ResumeSessionID: id,
		ExtraArgs:       []string{"--model", "sonnet", "--remote-control", "--effort", "medium"},
		PinnedFlags:     []string{"--model"},
	})
	if err != nil {
		t.Fatal(err)
	}
	assertModelEffort(t, argvOf(t, p), "sonnet", "high")
	e, _, _ := store.Get("p1", id)
	if e.Launch == nil || strings.Join(e.Launch.PinnedFlags, ",") != "--model" {
		t.Fatalf("pins not recorded: %+v", e.Launch)
	}
	killAndSettle(t, p)

	// A wake (or restore) replays the recorded launch, pins included.
	argv, _, err := mgr.ResumeArgv("p1", id)
	if err != nil {
		t.Fatal(err)
	}
	assertModelEffort(t, argv, "sonnet", "high")
}

// No transcript (or one that names no model): the launch flags stand.
func TestCreatePane_ResumeWithoutModelInfoKeepsLaunchFlags(t *testing.T) {
	mgr, store, cwd := newLaunchTestManager(t)
	id := sessions.NewUUID()
	writeFakeTranscript(t, cwd, id)
	if err := store.Upsert("p1", orphanClaudeRow(id, cwd, nil, time.Now().UTC())); err != nil {
		t.Fatal(err)
	}
	p, err := mgr.CreatePaneWith("p1", proto.PaneKindClaude, 80, 24, CreatePaneOptions{
		ResumeSessionID: id,
		ExtraArgs:       defaultModelFlags,
	})
	if err != nil {
		t.Fatal(err)
	}
	assertModelEffort(t, argvOf(t, p), "opus", "medium")
}
