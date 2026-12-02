package pty

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/rudie-verweij/reck-connect/daemon/internal/config"
	"github.com/rudie-verweij/reck-connect/daemon/internal/sessions"
	"github.com/rudie-verweij/reck-connect/proto"
)

// Issues #191 / #192: respawned panes must keep the launch extras they were
// created with, and a message-less session must come back fresh instead of
// through a --resume that leaves a dead pane.

var satelliteFlags = []string{"--remote-control", "--effort", "high", "--enable-auto-mode", "--chrome"}

const satellitePrompt = "RECK-GLOBAL-PROMPT-MARKER"

// newLaunchTestManager is newManagerWithStore with a Claude stand-in that
// stays alive until killed: `sh -c 'sleep 60' claude <argv...>` keeps the
// daemon's argv visible in Cmd.Args, while a long-lived child lets a test
// register its exit sentinel before the pane exits (see killAndSettle).
// The cleanup kills every pane and waits for its exit bookkeeping, which
// writes to the sessions dir, before t.TempDir is removed.
func newLaunchTestManager(t *testing.T) (*Manager, *sessions.Store, string) {
	t.Helper()
	_, store, cwd := newManagerWithStore(t)
	mgr := NewManager(
		[]config.Project{{ID: "p1", Name: "P1", Cwd: cwd, Shell: []string{"/bin/sh"}}},
		[]string{"/bin/sh", "-c", "sleep 60", "claude"},
		filepath.Join(cwd, "projects.toml"),
		store,
	)
	t.Cleanup(func() {
		for _, p := range mgr.PanesInProject("p1") {
			killAndSettle(t, p)
		}
	})
	return mgr, store, cwd
}

// killAndSettle kills a live pane and blocks until all of its exit
// callbacks have run. The sentinel must be registered while the pane is
// still alive: exit callbacks run in registration order, so it then fires
// only after the manager's own bookkeeping. (On an already-exited pane
// OnExit replays at once, possibly before that bookkeeping finished.)
func killAndSettle(t *testing.T, p *Pane) {
	t.Helper()
	done := make(chan struct{})
	p.OnExit(func(string) { close(done) })
	p.Kill()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Errorf("pane %s did not finish exiting", p.ID)
	}
}

func argvOf(t *testing.T, p *Pane) []string {
	t.Helper()
	if p == nil || p.Cmd == nil {
		t.Fatal("pane has no Cmd")
	}
	return p.Cmd.Args
}

func hasFlag(argv []string, flag string) bool {
	for _, a := range argv {
		if a == flag {
			return true
		}
	}
	return false
}

func assertSatelliteLaunch(t *testing.T, argv []string) {
	t.Helper()
	for _, f := range satelliteFlags {
		if !hasFlag(argv, f) {
			t.Errorf("argv missing %q: %v", f, argv)
		}
	}
	if !strings.Contains(strings.Join(argv, " "), satellitePrompt) {
		t.Errorf("argv missing the global prompt layer: %v", argv)
	}
}

// writeTranscriptBody writes a Claude JSONL transcript with the given body
// at the canonical path for (cwd, sessionID) under $HOME/.claude/projects.
func writeTranscriptBody(t *testing.T, cwd, sessionID, body string) {
	t.Helper()
	home, _ := os.UserHomeDir()
	dir := filepath.Join(home, ".claude", "projects", sessions.EncodeCwd(cwd))
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, sessionID+".jsonl"), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

func orphanClaudeRow(id, cwd string, launch *sessions.LaunchSpec, at time.Time) sessions.Entry {
	return sessions.Entry{
		Kind:         proto.PaneKindClaude,
		SessionID:    id,
		Name:         "p1/" + id[:8],
		Cwd:          cwd,
		CreatedAt:    at,
		LastActiveAt: at,
		LastPaneID:   "p_ghost_" + id[:8],
		WasLive:      true,
		Launch:       launch,
	}
}

func TestCreatePane_freshClaudeRecordsLaunchSpec(t *testing.T) {
	mgr, store, _ := newLaunchTestManager(t)
	p, err := mgr.CreatePaneWith("p1", proto.PaneKindClaude, 80, 24, CreatePaneOptions{
		ExtraArgs:      satelliteFlags,
		GlobalPreamble: satellitePrompt,
	})
	if err != nil {
		t.Fatal(err)
	}
	e, ok, err := store.Get("p1", p.SessionID)
	if err != nil || !ok {
		t.Fatalf("row missing: ok=%v err=%v", ok, err)
	}
	if e.Launch == nil {
		t.Fatal("fresh pane did not record its launch spec")
	}
	if strings.Join(e.Launch.ExtraArgs, " ") != strings.Join(satelliteFlags, " ") || e.Launch.GlobalPreamble != satellitePrompt {
		t.Errorf("Launch = %+v", e.Launch)
	}
}

func TestRestoreOrphans_replaysRecordedLaunchFlags(t *testing.T) {
	mgr, store, cwd := newLaunchTestManager(t)
	id := sessions.NewUUID()
	writeFakeTranscript(t, cwd, id)
	launch := &sessions.LaunchSpec{ExtraArgs: satelliteFlags, GlobalPreamble: satellitePrompt}
	if err := store.Upsert("p1", orphanClaudeRow(id, cwd, launch, time.Now().UTC())); err != nil {
		t.Fatal(err)
	}

	if r := mgr.RestoreOrphans(80, 24); r.Restored != 1 {
		t.Fatalf("Restored = %d, want 1 (%+v)", r.Restored, r)
	}
	live := mgr.PanesInProject("p1")
	if len(live) != 1 {
		t.Fatalf("live panes = %d, want 1", len(live))
	}
	argv := argvOf(t, live[0])
	if !hasFlag(argv, "--resume") {
		t.Errorf("restored pane not resumed: %v", argv)
	}
	assertSatelliteLaunch(t, argv)
}

// The satellite's resume picker sends the global prompt but not the flags.
// The daemon must fill the flags from the row instead of dropping them.
func TestCreatePane_resumeWithoutFlagsUsesRecordedFlags(t *testing.T) {
	mgr, store, cwd := newLaunchTestManager(t)
	id := sessions.NewUUID()
	writeFakeTranscript(t, cwd, id)
	row := orphanClaudeRow(id, cwd, &sessions.LaunchSpec{ExtraArgs: satelliteFlags, GlobalPreamble: "stale prompt"}, time.Now().UTC())
	row.WasLive = false
	if err := store.Upsert("p1", row); err != nil {
		t.Fatal(err)
	}
	p, err := mgr.CreatePaneWith("p1", proto.PaneKindClaude, 80, 24, CreatePaneOptions{
		ResumeSessionID: id,
		GlobalPreamble:  satellitePrompt,
	})
	if err != nil {
		t.Fatal(err)
	}
	argv := argvOf(t, p)
	assertSatelliteLaunch(t, argv)
	if strings.Contains(strings.Join(argv, " "), "stale prompt") {
		t.Errorf("caller's prompt should win over the recorded one: %v", argv)
	}
}

// Rows written before Launch existed have no record. They borrow the most
// recent recorded launch in the project, rather than coming back bare.
func TestRestoreOrphans_legacyRowBorrowsLatestRecordedLaunch(t *testing.T) {
	mgr, store, cwd := newLaunchTestManager(t)
	now := time.Now().UTC()

	donor := orphanClaudeRow(sessions.NewUUID(), cwd, &sessions.LaunchSpec{ExtraArgs: satelliteFlags, GlobalPreamble: satellitePrompt}, now.Add(-time.Hour))
	donor.WasLive = false
	if err := store.Upsert("p1", donor); err != nil {
		t.Fatal(err)
	}
	legacyID := sessions.NewUUID()
	writeFakeTranscript(t, cwd, legacyID)
	if err := store.Upsert("p1", orphanClaudeRow(legacyID, cwd, nil, now)); err != nil {
		t.Fatal(err)
	}

	if r := mgr.RestoreOrphans(80, 24); r.Restored != 1 {
		t.Fatalf("Restored = %d, want 1 (%+v)", r.Restored, r)
	}
	live := mgr.PanesInProject("p1")
	if len(live) != 1 {
		t.Fatalf("live panes = %d, want 1", len(live))
	}
	assertSatelliteLaunch(t, argvOf(t, live[0]))
}

func TestRestoreOrphans_messagelessSessionStartsFresh(t *testing.T) {
	mgr, store, cwd := newLaunchTestManager(t)
	id := sessions.NewUUID()
	writeTranscriptBody(t, cwd, id,
		`{"type":"custom-title","customTitle":"p1/abc"}`+"\n"+`{"type":"agent-name","agentName":"p1/abc"}`+"\n")
	row := orphanClaudeRow(id, cwd, &sessions.LaunchSpec{ExtraArgs: satelliteFlags, GlobalPreamble: satellitePrompt}, time.Now().UTC())
	row.DisplayName = "review bot"
	if err := store.Upsert("p1", row); err != nil {
		t.Fatal(err)
	}

	r := mgr.RestoreOrphans(80, 24)
	if r.Restored != 1 || r.Failed != 0 {
		t.Fatalf("result = %+v, want 1 restored, 0 failed", r)
	}
	live := mgr.PanesInProject("p1")
	if len(live) != 1 {
		t.Fatalf("live panes = %d, want 1", len(live))
	}
	p := live[0]
	argv := argvOf(t, p)
	if hasFlag(argv, "--resume") {
		t.Errorf("message-less session was resumed; want a fresh start: %v", argv)
	}
	if !hasFlag(argv, "--session-id") {
		t.Errorf("fresh start missing --session-id: %v", argv)
	}
	assertSatelliteLaunch(t, argv)
	if p.SessionID == id {
		t.Errorf("fresh pane reused the empty session id")
	}

	old, ok, _ := store.Get("p1", id)
	if !ok || old.WasLive {
		t.Errorf("old empty row should stay but no longer be live: ok=%v row=%+v", ok, old)
	}
	fresh, ok, _ := store.Get("p1", p.SessionID)
	if !ok {
		t.Fatal("fresh row missing")
	}
	if fresh.DisplayName != "review bot" {
		t.Errorf("fresh row DisplayName = %q, want the empty session's label carried over", fresh.DisplayName)
	}

	// The next boot must not try the empty session again.
	killAndSettle(t, p)
	if again, _, _ := store.Get("p1", id); again.WasLive {
		t.Error("empty row resurfaced as live")
	}
}

func TestCreatePane_codexRestoreReplaysRecordedPrompt(t *testing.T) {
	mgr, _, _ := newCodexManager(t)
	first, err := mgr.CreatePaneWith("p1", proto.PaneKindCodex, 80, 24, CreatePaneOptions{GlobalPreamble: satellitePrompt})
	if err != nil {
		t.Fatalf("CreatePane: %v", err)
	}
	slot := first.SlotID
	mgr.RecordCodexThread(first.ID, "thread-abc")
	if err := mgr.DeletePane("p1", first.ID); err != nil {
		t.Fatal(err)
	}
	restored, err := mgr.CreatePaneWith("p1", proto.PaneKindCodex, 80, 24, CreatePaneOptions{RestoreSlotID: slot})
	if err != nil {
		t.Fatalf("restore: %v", err)
	}
	if !strings.Contains(strings.Join(argvOf(t, restored), " "), satellitePrompt) {
		t.Errorf("codex restore dropped the recorded global prompt: %v", restored.Cmd.Args)
	}
}
