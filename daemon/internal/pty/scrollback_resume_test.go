package pty

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/rudie-verweij/reck-connect/daemon/internal/events"
	"github.com/rudie-verweij/reck-connect/proto"
)

// withScrollback gives the env's manager a scrollback dir. Its panes run
// without holders, also under RECK_TEST_PANE_HOLDER=binary: these tests are
// about chats that end with the daemon (the Mac, a reboot), which a holder
// would keep running; the holder cases are in the restart e2e.
func withScrollback(t *testing.T, e *hibEnv) string {
	t.Helper()
	restoreHolderHost(t)
	DisablePaneHolders()
	dir := filepath.Join(t.TempDir(), "scrollback")
	e.mgr.scrollback = newScrollbackStore(dir)
	return dir
}

// restartedManager is what a daemon restart leaves: the old manager's
// panes are gone (ShutdownPanes kills them; no holders here), and a new
// manager with the same config, session index and scrollback dir starts.
func restartedManager(t *testing.T, e *hibEnv, scrollDir string) *Manager {
	t.Helper()
	e.mgr.ShutdownPanes()
	for _, p := range e.mgr.AllPanes() {
		waitState(t, p, proto.PaneStateExited)
	}
	m := NewManager(nil, e.mgr.claudeCmd, e.mgr.configPath, e.store)
	e.mgr.mu.RLock()
	for id, p := range e.mgr.projects {
		m.projects[id] = p
		m.projStoplight[id] = proto.StoplightGray
	}
	e.mgr.mu.RUnlock()
	m.scrollback = newScrollbackStore(scrollDir)
	m.memInfo = func() (uint64, uint64, error) { return 16 << 30, 12 << 30, nil }
	t.Cleanup(func() {
		for _, p := range m.AllPanes() {
			p.Kill()
		}
		time.Sleep(50 * time.Millisecond)
	})
	return m
}

func waitReplayHas(t *testing.T, p *Pane, want string) string {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		got := string(p.ReplayTail(scrollbackKeep * 2))
		if strings.Contains(got, want) {
			return got
		}
		if time.Now().After(deadline) {
			t.Fatalf("replay never showed %q; got %q", want, got)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// startMidTurn makes the pane's agent look busy, as a user prompt does.
func startMidTurn(p *Pane) {
	p.RecordEvent(events.Event{Kind: events.KindUserPrompt, At: time.Now()})
}

func TestResume_afterRestart_replaysScrollbackAndOffersContinueWhenMidTurn(t *testing.T) {
	e := newHibEnv(t)
	dir := withScrollback(t, e)
	pane, sub := e.claudePane(t, CreatePaneOptions{})
	oldID := pane.ID
	sid, _ := pane.CurrentSession()
	if err := pane.Write([]byte("said-before-the-restart\r")); err != nil {
		t.Fatal(err)
	}
	sub.waitOutput(t, "said-before-the-restart", 2*time.Second)
	startMidTurn(pane)
	if !e.mgr.scrollback.midTurn(oldID) {
		t.Fatal("a working agent should leave a mid-turn marker")
	}

	m := restartedManager(t, e, dir)
	if r := m.RestoreOrphans(0, 0); r.Restored != 1 {
		t.Fatalf("restore = %+v, want one restored", r)
	}
	np := paneForSession(m, sid)
	if np == nil || np.ID == oldID {
		t.Fatalf("resumed pane = %v, want a new pane", np)
	}
	// The new process's own output (its argv carries --resume).
	got := waitReplayHas(t, np, "--resume "+sid+"\r\nREADY")
	before := strings.Index(got, "said-before-the-restart")
	sep := strings.Index(got, "— resumed after a restart at ")
	ready := strings.LastIndex(got, "READY")
	if before < 0 || sep < before || ready < sep {
		t.Fatalf("replay order wrong (old=%d sep=%d new=%d): %q", before, sep, ready, got)
	}
	if !strings.Contains(got[before:sep], resumeModeReset) {
		t.Fatal("no mode reset between the old output and the separator")
	}
	if !np.ContinueOffered() || !np.Info().ContinueOffered {
		t.Fatal("a chat cut off mid-turn should offer Continue")
	}
	// Nothing is sent on its own (decision 5).
	time.Sleep(300 * time.Millisecond)
	if strings.Contains(string(np.ReplayTail(scrollbackKeep)), ContinuePrompt) {
		t.Fatal("the continue prompt reached the chat without a click")
	}
	// The old pane's files moved to the new pane.
	if _, _, ok := m.scrollback.read(oldID); ok || m.scrollback.midTurn(oldID) {
		t.Fatal("the old pane's files are still there")
	}
	if !m.scrollback.midTurn(np.ID) {
		t.Fatal("an open offer should survive another restart")
	}

	// Terminal chatter (a focus report) is not the user typing.
	if err := m.DeliverInput(np, []byte("\x1b[I")); err != nil {
		t.Fatal(err)
	}
	if !np.ContinueOffered() {
		t.Fatal("a focus report dropped the offer")
	}
	// Typing anything drops it.
	if err := m.DeliverInput(np, []byte("h")); err != nil {
		t.Fatal(err)
	}
	if np.ContinueOffered() || np.Info().ContinueOffered {
		t.Fatal("typing should drop the Continue offer")
	}
	if m.scrollback.midTurn(np.ID) {
		t.Fatal("the marker should go with the offer")
	}
}

func TestResume_afterRestart_idleChatGetsScrollbackButNoContinue(t *testing.T) {
	e := newHibEnv(t)
	dir := withScrollback(t, e)
	pane, sub := e.claudePane(t, CreatePaneOptions{})
	sid, _ := pane.CurrentSession()
	_ = pane.Write([]byte("idle-chat-output\r"))
	sub.waitOutput(t, "idle-chat-output", 2*time.Second)
	startMidTurn(pane)
	pane.RecordEvent(events.Event{Kind: events.KindStop, At: time.Now()})
	if e.mgr.scrollback.midTurn(pane.ID) {
		t.Fatal("a finished turn should clear the marker")
	}

	m := restartedManager(t, e, dir)
	m.RestoreOrphans(0, 0)
	np := paneForSession(m, sid)
	if np == nil {
		t.Fatal("not resumed")
	}
	waitReplayHas(t, np, "idle-chat-output")
	if np.ContinueOffered() {
		t.Fatal("an idle chat must not offer Continue")
	}
}

func TestResume_dormantRestoreKeepsScrollbackAndOffer(t *testing.T) {
	e := newHibEnv(t)
	e.mgr.hibernateAfter = testHibernateAfter
	dir := withScrollback(t, e)
	pane, sub := e.claudePane(t, CreatePaneOptions{})
	sid, _ := pane.CurrentSession()
	_ = pane.Write([]byte("before-reboot\r"))
	sub.waitOutput(t, "before-reboot", 2*time.Second)
	startMidTurn(pane)

	m := restartedManager(t, e, dir)
	m.hibernateAfter = testHibernateAfter
	// No memory to spare: the awake chat comes back sleeping.
	m.memInfo = func() (uint64, uint64, error) { return 16 << 30, 1 << 30, nil }
	if r := m.RestoreOrphans(0, 0); r.Dormant != 1 {
		t.Fatalf("restore = %+v, want one dormant", r)
	}
	np := paneForSession(m, sid)
	if np == nil || !np.IsHibernated() {
		t.Fatal("want a sleeping pane")
	}
	got := waitReplayHas(t, np, SleepingLine)
	if !strings.Contains(got, "before-reboot") || !strings.Contains(got, "— resumed after") {
		t.Fatalf("dormant replay lacks the old output or separator: %q", got)
	}
	if strings.Index(got, "— resumed after") > strings.LastIndex(got, SleepingLine) {
		t.Fatal("separator should come before the sleeping line")
	}
	if !np.ContinueOffered() {
		t.Fatal("a mid-turn chat restored asleep should still offer Continue")
	}
}

func TestContinueOffer_takeIsOnceAndReofferable(t *testing.T) {
	e := newHibEnv(t)
	withScrollback(t, e)
	pane, _ := e.claudePane(t, CreatePaneOptions{})
	if pane.TakeContinueOffer() {
		t.Fatal("a fresh pane has no offer to take")
	}
	pane.offerContinue()
	if !pane.ContinueOffered() || !e.mgr.scrollback.midTurn(pane.ID) {
		t.Fatal("offer not recorded")
	}
	if !pane.TakeContinueOffer() {
		t.Fatal("take should succeed once")
	}
	if pane.TakeContinueOffer() {
		t.Fatal("take should succeed only once")
	}
	if e.mgr.scrollback.midTurn(pane.ID) {
		t.Fatal("marker should be cleared with the offer")
	}
	pane.offerContinue()
	if err := e.mgr.DismissContinue("p1", pane.ID); err != nil {
		t.Fatal(err)
	}
	if pane.ContinueOffered() {
		t.Fatal("dismiss should drop the offer")
	}
	if err := e.mgr.DismissContinue("p1", "p_nope"); err == nil {
		t.Fatal("dismiss of an unknown pane should fail")
	}
}

func TestDeletePane_removesScrollbackFiles(t *testing.T) {
	e := newHibEnv(t)
	withScrollback(t, e)
	pane, sub := e.claudePane(t, CreatePaneOptions{})
	_ = pane.Write([]byte("bye\r"))
	sub.waitOutput(t, "bye", 2*time.Second)
	startMidTurn(pane)
	pane.scroll.rec.flush()
	if _, _, ok := e.mgr.scrollback.read(pane.ID); !ok {
		t.Fatal("nothing saved")
	}
	if err := e.mgr.DeletePane("p1", pane.ID); err != nil {
		t.Fatal(err)
	}
	time.Sleep(scrollbackFlushDelay + 200*time.Millisecond)
	if _, _, ok := e.mgr.scrollback.read(pane.ID); ok || e.mgr.scrollback.midTurn(pane.ID) {
		t.Fatal("a closed chat's files should be removed")
	}
}

// Review M1: a Continue whose send failed is not offered again once the
// user sent a message of their own meanwhile (typed and submitted).
func TestRestoreContinueOffer_notAfterTheUserSentTheirOwn(t *testing.T) {
	e := newHibEnv(t)
	withScrollback(t, e)
	pane, _ := e.claudePane(t, CreatePaneOptions{})
	pane.offerContinue()
	takenAt := time.Now()
	if !pane.TakeContinueOffer() {
		t.Fatal("no offer to take")
	}
	time.Sleep(2 * time.Millisecond)
	if err := e.mgr.DeliverInput(pane, []byte("do X\r")); err != nil {
		t.Fatal(err)
	}
	pane.RestoreContinueOffer(takenAt)
	if pane.ContinueOffered() {
		t.Fatal("the offer came back after the user sent their own message")
	}
	// Terminal chatter alone does not count as the user.
	pane.offerContinue()
	takenAt = time.Now()
	pane.TakeContinueOffer()
	time.Sleep(2 * time.Millisecond)
	_ = e.mgr.DeliverInput(pane, []byte("\x1b[I"))
	pane.RestoreContinueOffer(takenAt)
	if !pane.ContinueOffered() {
		t.Fatal("a focus report kept the offer from coming back")
	}
}

// Review LOW: only agent chats keep their output on disk; a shell's output
// (env dumps, anything) is not saved.
func TestScrollback_shellPanesSaveNothing(t *testing.T) {
	e := newHibEnv(t)
	dir := withScrollback(t, e)
	p, err := e.mgr.CreatePane("p1", proto.PaneKindShell, 80, 24)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = e.mgr.DeletePane("p1", p.ID) })
	_ = p.Write([]byte("echo shell-output\r"))
	waitReplayHas(t, p, "shell-output")
	time.Sleep(scrollbackFlushDelay + 300*time.Millisecond)
	if _, err := os.Stat(filepath.Join(dir, p.ID+".log")); !os.IsNotExist(err) {
		t.Fatalf("a shell pane saved its output: %v", err)
	}
}
