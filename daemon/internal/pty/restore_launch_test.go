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

// A client-initiated resume runs with what the client sends and nothing
// else: flags the user has since removed from Settings (here a permission
// flag) must not come back from the record. The row then records the new,
// flagless launch, so the next reboot does not bring them back either.
func TestCreatePane_clientResumeDoesNotReplayRecordedFlags(t *testing.T) {
	mgr, store, cwd := newLaunchTestManager(t)
	id := sessions.NewUUID()
	writeFakeTranscript(t, cwd, id)
	stale := &sessions.LaunchSpec{ExtraArgs: []string{"--dangerously-skip-permissions"}, GlobalPreamble: "stale prompt"}
	row := orphanClaudeRow(id, cwd, stale, time.Now().UTC())
	row.WasLive = false
	if err := store.Upsert("p1", row); err != nil {
		t.Fatal(err)
	}
	p, err := mgr.CreatePaneWith("p1", proto.PaneKindClaude, 80, 24, CreatePaneOptions{ResumeSessionID: id})
	if err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(argvOf(t, p), " ")
	if strings.Contains(joined, "--dangerously-skip-permissions") || strings.Contains(joined, "stale prompt") {
		t.Fatalf("client resume replayed recorded extras: %v", p.Cmd.Args)
	}
	got, _, _ := store.Get("p1", id)
	if !got.Launch.IsEmpty() {
		t.Errorf("row still records the removed extras after a flagless resume: %+v", got.Launch)
	}

	// And a reboot now restores the session without them.
	done := make(chan struct{})
	p.OnExit(func(string) { close(done) })
	if err := mgr.DeletePane("p1", p.ID); err != nil {
		t.Fatal(err)
	}
	<-done
	if err := store.SetLive("p1", id, true); err != nil {
		t.Fatal(err)
	}
	if r := mgr.RestoreOrphans(80, 24); r.Restored != 1 {
		t.Fatalf("Restored = %d, want 1 (%+v)", r.Restored, r)
	}
	for _, lp := range mgr.PanesInProject("p1") {
		if lp.ID != p.ID && hasFlag(argvOf(t, lp), "--dangerously-skip-permissions") {
			t.Errorf("restore brought back a removed flag: %v", lp.Cmd.Args)
		}
	}
}

func TestCreatePane_clientResumeUsesAndRecordsItsOwnFlags(t *testing.T) {
	mgr, store, cwd := newLaunchTestManager(t)
	id := sessions.NewUUID()
	writeFakeTranscript(t, cwd, id)
	row := orphanClaudeRow(id, cwd, nil, time.Now().UTC())
	row.WasLive = false
	if err := store.Upsert("p1", row); err != nil {
		t.Fatal(err)
	}
	p, err := mgr.CreatePaneWith("p1", proto.PaneKindClaude, 80, 24, CreatePaneOptions{
		ResumeSessionID: id, ExtraArgs: satelliteFlags, GlobalPreamble: satellitePrompt,
	})
	if err != nil {
		t.Fatal(err)
	}
	assertSatelliteLaunch(t, argvOf(t, p))
	got, _, _ := store.Get("p1", id)
	if got.Launch == nil || strings.Join(got.Launch.ExtraArgs, " ") != strings.Join(satelliteFlags, " ") {
		t.Errorf("legacy row not recorded after a resume that supplied flags: %+v", got.Launch)
	}
}

// A recorded flag that no longer validates must not cost the session its
// auto-restore: the daemon retries without the recorded extras.
func TestRestoreOrphans_invalidRecordedFlagsFallBackToBareRespawn(t *testing.T) {
	mgr, store, cwd := newLaunchTestManager(t)
	id := sessions.NewUUID()
	writeFakeTranscript(t, cwd, id)
	bad := &sessions.LaunchSpec{ExtraArgs: []string{"--add-dir", "/etc"}}
	if err := store.Upsert("p1", orphanClaudeRow(id, cwd, bad, time.Now().UTC())); err != nil {
		t.Fatal(err)
	}
	if r := mgr.RestoreOrphans(80, 24); r.Restored != 1 || r.Failed != 0 {
		t.Fatalf("result = %+v, want 1 restored", r)
	}
	live := mgr.PanesInProject("p1")
	if len(live) != 1 || hasFlag(argvOf(t, live[0]), "--add-dir") {
		t.Fatalf("want one bare resumed pane, got %d panes", len(live))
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
	// A newer row from a spawn no client configured (e.g. a default
	// starter pane) records no extras; it must not be borrowed.
	blank := orphanClaudeRow(sessions.NewUUID(), cwd, &sessions.LaunchSpec{}, now.Add(-time.Minute))
	blank.WasLive = false
	if err := store.Upsert("p1", blank); err != nil {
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

// assertRestartedUnderSameID checks a message-less session came back as a
// fresh Claude session under its own id (issue #194): --session-id, not
// --resume, same row and label, old transcript moved aside.
func assertRestartedUnderSameID(t *testing.T, store *sessions.Store, cwd, id string, p *Pane) {
	t.Helper()
	argv := argvOf(t, p)
	if hasFlag(argv, "--resume") {
		t.Errorf("message-less session was resumed; want a fresh start: %v", argv)
	}
	if p.SessionID != id {
		t.Errorf("pane SessionID = %q, want the original %q so tabs stay bound", p.SessionID, id)
	}
	gotID := ""
	for i, a := range argv {
		if a == "--session-id" && i+1 < len(argv) {
			gotID = argv[i+1]
		}
	}
	if gotID != id {
		t.Errorf("--session-id = %q, want %q: %v", gotID, id, argv)
	}
	row, ok, _ := store.Get("p1", id)
	if !ok || !row.WasLive || row.LastPaneID != p.ID {
		t.Errorf("row not rebound to the new pane: ok=%v row=%+v", ok, row)
	}
	if row.DisplayName != "review bot" {
		t.Errorf("DisplayName = %q, want the label kept", row.DisplayName)
	}
	home, _ := os.UserHomeDir()
	dir := filepath.Join(home, ".claude", "projects", sessions.EncodeCwd(cwd))
	if _, err := os.Stat(filepath.Join(dir, id+".jsonl")); err == nil {
		t.Error("empty transcript still at its path; Claude would refuse the --session-id")
	}
	aside, _ := filepath.Glob(filepath.Join(dir, id+".jsonl.empty-*"))
	if len(aside) != 1 {
		t.Errorf("want the empty transcript kept aside once, found %v", aside)
	}
}

func TestRestoreOrphans_messagelessSessionRestartsUnderSameID(t *testing.T) {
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
	assertRestartedUnderSameID(t, store, cwd, id, live[0])
	assertSatelliteLaunch(t, argvOf(t, live[0]))
}

// Resuming a message-less session from a tab or the picker must not give a
// dead pane either, and must keep the tab's session id.
func TestCreatePane_resumeOfMessagelessSessionRestartsUnderSameID(t *testing.T) {
	mgr, store, cwd := newLaunchTestManager(t)
	id := sessions.NewUUID()
	writeTranscriptBody(t, cwd, id, `{"type":"custom-title","customTitle":"p1/abc"}`+"\n")
	row := orphanClaudeRow(id, cwd, nil, time.Now().UTC())
	row.WasLive = false
	row.DisplayName = "review bot"
	if err := store.Upsert("p1", row); err != nil {
		t.Fatal(err)
	}
	p, err := mgr.CreatePaneWith("p1", proto.PaneKindClaude, 80, 24, CreatePaneOptions{
		ResumeSessionID: id, ExtraArgs: satelliteFlags, GlobalPreamble: satellitePrompt,
	})
	if err != nil {
		t.Fatal(err)
	}
	assertRestartedUnderSameID(t, store, cwd, id, p)
	assertSatelliteLaunch(t, argvOf(t, p))
}

func TestRestoreOrphans_codexReplaysRecordedPrompt(t *testing.T) {
	mgr, store, _ := newCodexManager(t)
	first, err := mgr.CreatePaneWith("p1", proto.PaneKindCodex, 80, 24, CreatePaneOptions{GlobalPreamble: satellitePrompt})
	if err != nil {
		t.Fatalf("CreatePane: %v", err)
	}
	slot := first.SlotID
	mgr.RecordCodexThread(first.ID, "thread-abc")
	if err := mgr.DeletePane("p1", first.ID); err != nil {
		t.Fatal(err)
	}
	// Simulate a reboot: the row was live when the daemon went down.
	if err := store.SetLive("p1", slot, true); err != nil {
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
	if !strings.Contains(strings.Join(argv, " "), satellitePrompt) {
		t.Errorf("codex restore dropped the recorded global prompt: %v", argv)
	}
	if last := argv[len(argv)-1]; last != "thread-abc" {
		t.Errorf("argv ends with %q, want the thread UUID last", last)
	}
}
