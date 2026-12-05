package pty

import (
	"strings"
	"testing"
	"time"

	"github.com/rudie-verweij/reck-connect/daemon/internal/sessions"
	rproto "github.com/rudie-verweij/reck-connect/proto"
)

// Lows from the phase 4 (#261) final review, fixed with phase 5.

// LOW 1: a crash between a session switch's index writes and the async
// set-meta leaves the holder's meta naming the old session, whose row is no
// longer live. That is not a user close: another live row of the project
// points at the same pane, so the chat is taken back under that session.
func TestReattach_sessionSwitchCrashWindowAdoptsNewSession(t *testing.T) {
	host, env, p1 := fakeReattach(t)
	oldSID, _ := p1.CurrentSession()
	newSID := "11111111-2222-3333-4444-555555555555"
	now := time.Now().UTC()
	if err := env.store.Upsert("p1", sessions.Entry{Kind: rproto.PaneKindClaude, SessionID: newSID, Name: "switched",
		Cwd: env.dir, CreatedAt: now, LastActiveAt: now, LastPaneID: p1.ID, WasLive: true, Awake: awakeTrue()}); err != nil {
		t.Fatal(err)
	}
	if err := env.store.SetLive("p1", oldSID, false); err != nil {
		t.Fatal(err)
	}
	m2 := env.manager()
	res := m2.ReattachHolders()
	if res.Reattached != 1 || res.Stopped != 0 {
		t.Fatalf("ReattachHolders = %+v, want the chat taken back", res)
	}
	if host.holder(t, p1.ID).count("stop") != 0 {
		t.Fatal("holder stopped")
	}
	p2, ok := m2.PaneByID(p1.ID)
	if !ok {
		t.Fatal("pane not registered")
	}
	if sid, _ := p2.CurrentSession(); sid != newSID {
		t.Fatalf("session = %q, want the switched-to %q", sid, newSID)
	}
	killAndSettle(t, p2)
}

// LOW 1, the other side: no other live row points at the pane, so the
// not-live row still means the user closed the chat.
func TestReattach_notLiveWithoutOtherRowStillStops(t *testing.T) {
	_, env, p1 := fakeReattach(t)
	sid, _ := p1.CurrentSession()
	if err := env.store.SetLive("p1", sid, false); err != nil {
		t.Fatal(err)
	}
	if res := env.manager().ReattachHolders(); res.Stopped != 1 {
		t.Fatalf("ReattachHolders = %+v, want the holder stopped", res)
	}
}

// LOW 2: a crash between a wake's Restart and its Awake=true write leaves
// the user's sleep record behind; the holder started after that sleep, so
// it is the woken chat and is taken back.
func TestReattach_sleepRecordOlderThanHolderIsIgnored(t *testing.T) {
	_, env, p1 := fakeReattach(t)
	sid, _ := p1.CurrentSession()
	if err := env.store.SetAsleep("p1", sid, rproto.SleepRecord{SleptAt: time.Now().Add(-time.Hour), Reason: rproto.SleepReasonUser}); err != nil {
		t.Fatal(err)
	}
	m2 := env.manager()
	if res := m2.ReattachHolders(); res.Reattached != 1 {
		t.Fatalf("ReattachHolders = %+v, want the woken chat taken back", res)
	}
	p2, _ := m2.PaneByID(p1.ID)
	if e, ok, _ := env.store.Get("p1", sid); !ok || e.Awake == nil || !*e.Awake {
		t.Fatalf("row after reattach = %+v, want awake", e)
	}
	killAndSettle(t, p2)
}

// LOW 3: with the switch off, leftover holders are stopped in parallel. One
// that doesn't answer still keeps its chat from being resumed next to it,
// but the refusal gives advice that works with the switch off, and
// StopHeldElsewhere can stop it (it does not answer "pane holders are off").
func TestStopLeftoverHolders_parallelAndUnreachableStoppable(t *testing.T) {
	restoreHolderHost(t)
	host := newFakeHolderHost(t)
	setPaneHolderHost(host)
	env := newReattachEnv(t, `exec cat`)
	m1 := env.manager()
	const n = 6
	var ids []string
	for i := 0; i < n; i++ {
		p, err := m1.CreatePane("p1", rproto.PaneKindShell, 80, 24)
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, p.ID)
	}
	shutdownAndWait(t, m1)
	const delay = 300 * time.Millisecond
	for _, id := range ids {
		h := host.holder(t, id)
		h.mu.Lock()
		h.dialDelay = delay
		h.mu.Unlock()
	}
	blocked := host.holder(t, ids[0])
	blocked.mu.Lock()
	blocked.dialBlocked = true
	blocked.mu.Unlock()
	setPaneHolderHost(nil)

	m2 := env.manager()
	start := time.Now()
	res := m2.stopLeftoverHolders(host)
	if d := time.Since(start); d > n*delay/2 {
		t.Fatalf("stopping %d leftovers took %v; stops are serial", n, d)
	}
	if res.Stopped != n-1 || res.Failed != 1 {
		t.Fatalf("stopLeftoverHolders = %+v", res)
	}
	err := m2.heldElsewhereErr(ids[0])
	if err == nil {
		t.Fatal("unreachable leftover's chat may be resumed next to it")
	}
	if strings.Contains(err.Error(), "close the project") {
		t.Fatalf("advice does not apply to a holder of unknown project: %v", err)
	}
	blocked.mu.Lock()
	blocked.dialBlocked = false
	blocked.dialDelay = 0
	blocked.mu.Unlock()
	if err := m2.StopHeldElsewhere(ids[0]); err != nil {
		t.Fatalf("StopHeldElsewhere with the switch off = %v", err)
	}
	if blocked.count("stop") != 1 {
		t.Fatal("left-alone holder not stopped")
	}
	if err := m2.heldElsewhereErr(ids[0]); err != nil {
		t.Fatalf("still held after the stop: %v", err)
	}
}
