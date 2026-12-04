package pty

import (
	"testing"
	"time"

	"github.com/rudie-verweij/reck-connect/daemon/internal/sessions"
	"github.com/rudie-verweij/reck-connect/proto"
)

// Issue #196: `/resume` or `/clear` inside a pane switches Claude to another
// session id. The daemon must follow, or the next restart restores the
// launch id (an empty stub) instead of the conversation the user was in.

func TestRecordClaudeSession_rebindsPaneToSwitchedSession(t *testing.T) {
	mgr, store, cwd := newLaunchTestManager(t)
	p, err := mgr.CreatePaneWith("p1", proto.PaneKindClaude, 80, 24, CreatePaneOptions{
		ExtraArgs: satelliteFlags, GlobalPreamble: satellitePrompt,
	})
	if err != nil {
		t.Fatal(err)
	}
	launchID := p.SessionID
	if err := store.SetDisplayName("p1", launchID, "unidis-CHAT"); err != nil {
		t.Fatal(err)
	}

	// An older conversation the user picks with /resume inside the pane.
	target := sessions.NewUUID()
	writeFakeTranscript(t, cwd, target)
	old := orphanClaudeRow(target, cwd, nil, time.Now().UTC().Add(-time.Hour))
	old.WasLive = false
	old.Name = "p1/old-conv"
	if err := store.Upsert("p1", old); err != nil {
		t.Fatal(err)
	}

	mgr.RecordClaudeSession(p.ID, target, cwd)

	if got, _ := p.CurrentSession(); got != target {
		t.Fatalf("pane session = %q, want the switched-to %q", got, target)
	}
	if info := p.Info(); info.SessionID != target {
		t.Errorf("pane info session_id = %q, want %q", info.SessionID, target)
	}
	row, ok, _ := store.Get("p1", target)
	if !ok || !row.WasLive || row.LastPaneID != p.ID {
		t.Fatalf("target row not bound to the pane: ok=%v row=%+v", ok, row)
	}
	if row.DisplayName != "unidis-CHAT" {
		t.Errorf("label not carried to the switched session: %q", row.DisplayName)
	}
	if row.Launch == nil || len(row.Launch.ExtraArgs) != len(satelliteFlags) {
		t.Errorf("launch record not carried over: %+v", row.Launch)
	}
	stub, _, _ := store.Get("p1", launchID)
	if stub.WasLive || stub.DisplayName != "" {
		t.Errorf("launch row should be retired and unlabelled: %+v", stub)
	}

	// A restart now restores the real conversation, with its flags.
	done := make(chan struct{})
	p.OnExit(func(string) { close(done) })
	if err := mgr.DeletePane("p1", p.ID); err != nil {
		t.Fatal(err)
	}
	<-done
	if err := store.SetLive("p1", target, true); err != nil {
		t.Fatal(err)
	}
	if r := mgr.RestoreOrphans(80, 24); r.Restored != 1 {
		t.Fatalf("Restored = %d, want 1 (%+v)", r.Restored, r)
	}
	live := mgr.PanesInProject("p1")
	if len(live) != 1 || live[0].SessionID != target {
		t.Fatalf("restore did not bring back the switched-to session")
	}
	argv := argvOf(t, live[0])
	if !hasFlag(argv, "--resume") {
		t.Errorf("want --resume of the real conversation: %v", argv)
	}
	assertSatelliteLaunch(t, argv)
}

func TestRecordClaudeSession_createsRowForUnknownSession(t *testing.T) {
	// /clear mints a session id the index has never seen.
	mgr, store, cwd := newLaunchTestManager(t)
	p, err := mgr.CreatePane("p1", proto.PaneKindClaude, 80, 24)
	if err != nil {
		t.Fatal(err)
	}
	fresh := sessions.NewUUID()
	mgr.RecordClaudeSession(p.ID, fresh, cwd)
	row, ok, _ := store.Get("p1", fresh)
	if !ok || !row.WasLive || row.LastPaneID != p.ID || row.Cwd != cwd {
		t.Fatalf("no live row for the new session: ok=%v row=%+v", ok, row)
	}
}

func TestRecordClaudeSession_ignoresBadInput(t *testing.T) {
	mgr, store, cwd := newLaunchTestManager(t)
	a, err := mgr.CreatePane("p1", proto.PaneKindClaude, 80, 24)
	if err != nil {
		t.Fatal(err)
	}
	b, err := mgr.CreatePane("p1", proto.PaneKindClaude, 80, 24)
	if err != nil {
		t.Fatal(err)
	}
	aID, bID := a.SessionID, b.SessionID

	mgr.RecordClaudeSession(a.ID, "not-a-uuid", cwd)
	mgr.RecordClaudeSession(a.ID, "../../etc/passwd", cwd)
	mgr.RecordClaudeSession("p_nonexistent", sessions.NewUUID(), cwd)
	mgr.RecordClaudeSession(a.ID, aID, cwd) // same id: no-op
	// Another live pane already runs that session: never double-bind.
	mgr.RecordClaudeSession(a.ID, bID, cwd)

	if got, _ := a.CurrentSession(); got != aID {
		t.Errorf("pane a rebound to %q by bad input", got)
	}
	if row, _, _ := store.Get("p1", bID); row.LastPaneID != b.ID {
		t.Errorf("pane b's row was stolen: %+v", row)
	}

	shell, err := mgr.CreatePane("p1", proto.PaneKindShell, 80, 24)
	if err != nil {
		t.Fatal(err)
	}
	mgr.RecordClaudeSession(shell.ID, sessions.NewUUID(), cwd)
	if got, _ := shell.CurrentSession(); got != "" {
		t.Errorf("shell pane picked up a claude session %q", got)
	}
}

// Review finding 4: keep-awake is the user's setting for the pane, so it
// must follow the pane when /clear or /resume moves it to another session.
func TestRecordClaudeSession_carriesKeepAwake(t *testing.T) {
	mgr, store, cwd := newLaunchTestManager(t)
	p, err := mgr.CreatePane("p1", proto.PaneKindClaude, 80, 24)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = mgr.DeletePane("p1", p.ID)
		time.Sleep(50 * time.Millisecond)
	})
	if err := mgr.SetPaneKeepAwake("p1", p.ID, true); err != nil {
		t.Fatal(err)
	}
	target := sessions.NewUUID()
	mgr.RecordClaudeSession(p.ID, target, cwd)
	if got, _ := p.CurrentSession(); got != target {
		t.Fatalf("pane session = %q, want %q", got, target)
	}
	if !mgr.PaneKeepAwake(p) {
		t.Fatal("keep-awake was dropped by the in-pane session switch")
	}
	if row, ok, _ := store.Get("p1", target); !ok || !row.KeepAwake {
		t.Fatalf("new session row should carry keep_awake: ok=%v row=%+v", ok, row)
	}
}

// The inbox keeps a chat's subscriptions under its chat id, which holds the
// session id: a switch must be announced so they follow the tab.
func TestRecordClaudeSession_announcesSwitch(t *testing.T) {
	mgr, store, cwd := newLaunchTestManager(t)
	type move struct{ project, from, to string }
	var got []move
	mgr.OnSessionSwitch(func(project, from, to string) { got = append(got, move{project, from, to}) })
	p, err := mgr.CreatePaneWith("p1", proto.PaneKindClaude, 80, 24, CreatePaneOptions{})
	if err != nil {
		t.Fatal(err)
	}
	launchID := p.SessionID
	target := sessions.NewUUID()
	writeFakeTranscript(t, cwd, target)

	mgr.RecordClaudeSession(p.ID, target, cwd)
	mgr.RecordClaudeSession(p.ID, target, cwd) // unchanged: no second call

	if len(got) != 1 || got[0] != (move{"p1", launchID, target}) {
		t.Fatalf("switch announcements = %+v, want one p1 %s -> %s", got, launchID, target)
	}
	_ = store
}
