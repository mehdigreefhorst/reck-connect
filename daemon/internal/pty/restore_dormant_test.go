package pty

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/rudie-verweij/reck-connect/daemon/internal/sessions"
	"github.com/rudie-verweij/reck-connect/proto"
)

// seedLiveClaude records a Claude session as "was live under a pane the
// previous daemon run had", with a transcript on disk.
func seedLiveClaude(t *testing.T, e *hibEnv, name string) string {
	t.Helper()
	sid := sessions.NewUUID()
	writeFakeTranscript(t, e.projCwd, sid)
	now := time.Now().UTC()
	if err := e.store.Upsert("p1", sessions.Entry{
		Kind:         proto.PaneKindClaude,
		SessionID:    sid,
		Name:         name,
		Cwd:          e.projCwd,
		CreatedAt:    now,
		LastActiveAt: now,
		LastPaneID:   "p_ghost_" + name,
		WasLive:      true,
	}); err != nil {
		t.Fatal(err)
	}
	return sid
}

func seedLiveShell(t *testing.T, e *hibEnv) string {
	t.Helper()
	slot := sessions.NewUUID()
	now := time.Now().UTC()
	if err := e.store.Upsert("p1", sessions.Entry{
		Kind:         proto.PaneKindShell,
		SlotID:       slot,
		Cwd:          e.projCwd,
		ShellArgv:    []string{"/bin/sh"},
		CreatedAt:    now,
		LastActiveAt: now,
		LastPaneID:   "p_ghost_shell",
		WasLive:      true,
	}); err != nil {
		t.Fatal(err)
	}
	return slot
}

func paneForSession(m *Manager, sid string) *Pane {
	for _, p := range m.PanesInProject("p1") {
		if got, _ := p.CurrentSession(); got == sid {
			return p
		}
	}
	return nil
}

func TestRestoreOrphans_ClaudeComesBackDormant(t *testing.T) {
	e := newHibEnv(t)
	e.mgr.hibernateAfter = testHibernateAfter
	sid := seedLiveClaude(t, e, "one")
	seedLiveShell(t, e)

	r := e.mgr.RestoreOrphans(0, 0)
	if r.Dormant != 1 || r.Restored != 1 || r.Failed != 0 {
		t.Fatalf("restore = %+v, want Dormant=1 (claude) Restored=1 (shell) Failed=0", r)
	}
	time.Sleep(150 * time.Millisecond)
	if got := e.startCount(t); got != 0 {
		t.Fatalf("fake claude was started %d times; a dormant restore must not spawn", got)
	}
	pane := paneForSession(e.mgr, sid)
	if pane == nil {
		t.Fatal("restored claude pane should be listed in the project")
	}
	if pane.State() != proto.PaneStateHibernated {
		t.Fatalf("state = %q, want hibernated", pane.State())
	}
	if _, ok := e.mgr.PaneByID(pane.ID); !ok {
		t.Fatal("dormant pane should be reachable by id")
	}
	if !bytes.Contains(pane.ReplayTail(4096), []byte(SleepingLine)) {
		t.Fatal("dormant pane's replay should hold the sleeping line")
	}
	entry, ok, err := e.store.Get("p1", sid)
	if err != nil || !ok {
		t.Fatalf("entry missing: ok=%v err=%v", ok, err)
	}
	if !entry.WasLive || entry.LastPaneID != pane.ID {
		t.Fatalf("entry WasLive=%v LastPaneID=%q, want true/%q", entry.WasLive, entry.LastPaneID, pane.ID)
	}
	detail, ok := e.mgr.ProjectDetail("p1")
	if !ok {
		t.Fatal("project detail missing")
	}
	seen := false
	for _, p := range detail.Panes {
		if p.ID == pane.ID {
			seen = true
			if p.State != proto.PaneStateHibernated || p.SessionID != sid {
				t.Fatalf("wire pane = %+v, want hibernated with session %s", p, sid)
			}
		}
	}
	if !seen {
		t.Fatal("dormant pane missing from project detail")
	}

	// A second pass must not register it again.
	r2 := e.mgr.RestoreOrphans(0, 0)
	if r2.Dormant != 0 || r2.Restored != 0 {
		t.Fatalf("second restore = %+v, want nothing new", r2)
	}
	if n := len(e.mgr.PanesInProject("p1")); n != 2 {
		t.Fatalf("panes = %d, want 2", n)
	}
}

func TestRestoreOrphans_DormantPaneWakesOnInput(t *testing.T) {
	setWakeFlushTimeout(t, 200*time.Millisecond)
	e := newHibEnv(t)
	e.mgr.hibernateAfter = testHibernateAfter
	sid := seedLiveClaude(t, e, "one")
	e.mgr.RestoreOrphans(0, 0)
	pane := paneForSession(e.mgr, sid)
	if pane == nil {
		t.Fatal("no dormant pane")
	}
	sub := subscribeForTest(pane)
	if err := e.mgr.DeliverInput(pane, []byte("zq")); err != nil {
		t.Fatal(err)
	}
	out := sub.waitOutput(t, "READY", 5*time.Second)
	if !bytes.Contains([]byte(out), []byte("--resume "+sid)) {
		t.Fatalf("woken pane should resume %s; output %q", sid, out)
	}
	sub.waitOutput(t, "zq", 5*time.Second)
	if got := e.startCount(t); got != 1 {
		t.Fatalf("fake claude starts = %d, want 1", got)
	}
}

func TestRestoreOrphans_DormantPaneCanBeClosed(t *testing.T) {
	e := newHibEnv(t)
	e.mgr.hibernateAfter = testHibernateAfter
	sid := seedLiveClaude(t, e, "one")
	e.mgr.RestoreOrphans(0, 0)
	pane := paneForSession(e.mgr, sid)
	if pane == nil {
		t.Fatal("no dormant pane")
	}
	done := make(chan error, 1)
	go func() { done <- e.mgr.DeletePane("p1", pane.ID) }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("DeletePane: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("closing a sleeping pane hung")
	}
	if pane.State() != proto.PaneStateExited {
		t.Fatalf("state = %q, want exited", pane.State())
	}
	if entry, _, _ := e.store.Get("p1", sid); entry.WasLive {
		t.Fatal("closing a sleeping pane should clear was_live so it does not come back")
	}
	if n := len(e.mgr.PanesInProject("p1")); n != 0 {
		t.Fatalf("panes = %d, want 0", n)
	}
}

func TestRestoreOrphans_DormantWorktreeGoneStaysReadOnly(t *testing.T) {
	e := newHibEnv(t) // projCwd is not a git repo, so worktrees cannot be confirmed
	e.mgr.hibernateAfter = testHibernateAfter
	home, _ := os.UserHomeDir()
	gone := filepath.Join(home, ".claude", "projects", sessions.EncodeCwd(e.projCwd)+"--claude-worktrees-removed")
	if err := os.MkdirAll(gone, 0o755); err != nil {
		t.Fatal(err)
	}
	sid := sessions.NewUUID()
	if err := os.WriteFile(filepath.Join(gone, sid+".jsonl"), []byte(`{"type":"user"}`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	if err := e.store.Upsert("p1", sessions.Entry{
		Kind: proto.PaneKindClaude, SessionID: sid, Name: "p1/gone", Cwd: e.projCwd,
		CreatedAt: now, LastActiveAt: now, LastPaneID: "p_old", WasLive: true,
	}); err != nil {
		t.Fatal(err)
	}
	r := e.mgr.RestoreProjectOrphans("p1", e.projCwd, 80, 24)
	if r.ReadOnly != 1 || r.Dormant != 0 || r.Restored != 0 {
		t.Fatalf("restore = %+v, want ReadOnly=1 and nothing registered", r)
	}
	if n := len(e.mgr.PanesInProject("p1")); n != 0 {
		t.Fatalf("panes = %d, want 0", n)
	}
	if entry, _, _ := e.store.Get("p1", sid); entry.WasLive {
		t.Fatal("was_live should be cleared for a read-only session")
	}
}

func TestRestoreOrphans_EagerWhenHibernationOff(t *testing.T) {
	e := newHibEnv(t) // hibernateAfter is zero
	sid := seedLiveClaude(t, e, "one")
	r := e.mgr.RestoreOrphans(0, 0)
	if r.Restored != 1 || r.Dormant != 0 {
		t.Fatalf("restore = %+v, want Restored=1 Dormant=0", r)
	}
	e.waitStarts(t, 1)
	pane := paneForSession(e.mgr, sid)
	if pane == nil || pane.State() != proto.PaneStateRunning {
		t.Fatal("with hibernation off the pane should be spawned and running")
	}
}

func TestRestoreProjectOrphans_ClaudeComesBackDormant(t *testing.T) {
	// The path UnarchiveProject takes.
	e := newHibEnv(t)
	e.mgr.hibernateAfter = testHibernateAfter
	sid := seedLiveClaude(t, e, "one")
	r := e.mgr.RestoreProjectOrphans("p1", e.projCwd, 80, 24)
	if r.Dormant != 1 {
		t.Fatalf("restore = %+v, want Dormant=1", r)
	}
	if pane := paneForSession(e.mgr, sid); pane == nil || !pane.IsHibernated() {
		t.Fatal("pane should be registered hibernated")
	}
	if got := e.startCount(t); got != 0 {
		t.Fatalf("fake claude starts = %d, want 0", got)
	}
}

func TestHibernateSweep_LeavesDormantPanesAlone(t *testing.T) {
	e := newHibEnv(t)
	e.mgr.hibernateAfter = testHibernateAfter
	seedLiveClaude(t, e, "one")
	e.mgr.RestoreOrphans(0, 0)
	if n := e.mgr.hibernateSweep(time.Now().Add(1000 * time.Hour)); n != 0 {
		t.Fatalf("sweep acted on %d already-sleeping panes", n)
	}
}
