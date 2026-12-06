package pty

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/rudie-verweij/reck-connect/daemon/internal/events"
	"github.com/rudie-verweij/reck-connect/daemon/internal/hookspool"
	rproto "github.com/rudie-verweij/reck-connect/proto"
)

// Phase 6 of docs/plans/chats-survive-daemon-restart.md ("Station on"):
// /health's view of the holders, and the phase 5 review lows.

// With the switch off the status still says so: off, no holders.
func TestHolderStatus_switchOff(t *testing.T) {
	restoreHolderHost(t)
	setPaneHolderHost(nil)
	m := NewManager(nil, nil, "", nil)
	st := m.HolderStatus()
	if st == nil {
		t.Fatal("HolderStatus = nil with the switch off")
	}
	if st.Enabled || st.Scoped || st.Count != 0 || len(st.Versions) != 0 || st.Reattached != 0 {
		t.Fatalf("status = %+v, want off and empty", st)
	}
	if st.ScopeNote == "" {
		t.Fatal("no note saying why chats get no scope")
	}
}

// On: the count and versions of the holders panes run on now, the boot
// scan's result, and the spool replay counters.
func TestHolderStatus_countsVersionsAndSpool(t *testing.T) {
	host, env, p1 := fakeReattach(t)
	dir := withSpool(t, host)
	base := time.Now()
	spoolLine(t, dir, p1.ID, "user_prompt", base.Add(-time.Hour), "old")
	spoolLine(t, dir, p1.ID, "", base.Add(time.Second), "u1")
	spoolLine(t, dir, p1.ID, "", base.Add(2*time.Second), "u2")
	spoolLine(t, dir, p1.ID, "stop", base.Add(3*time.Second), "stop")
	path, _ := hookspool.Path(dir, p1.ID)
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = f.WriteString("not json\n")
	f.Close()

	m2 := env.manager()
	m2.SetSpoolReplayer((&recordingReplayer{}).replay)
	if res := m2.ReattachHolders(); res.Reattached != 1 {
		t.Fatalf("ReattachHolders = %+v", res)
	}
	p2, _ := m2.PaneByID(p1.ID)
	defer killAndSettle(t, p2)

	st := m2.HolderStatus()
	if st == nil || !st.Enabled || st.Count != 1 || st.Reattached != 1 {
		t.Fatalf("status = %+v, want on, 1 holder, 1 reattached", st)
	}
	if st.Versions["fake"] != 1 || len(st.Versions) != 1 {
		t.Fatalf("versions = %v, want fake:1", st.Versions)
	}
	// Replayed: old, u2, stop (3 applied; the first run saw no event, so
	// none is stale); u1 dropped; one bad line.
	want := rproto.PaneHolderSpoolStats{Applied: 3, Invalid: 1, UsageDropped: 1}
	if st.Spool != want {
		t.Fatalf("spool = %+v, want %+v", st.Spool, want)
	}
}

// An incompatible holder has no pane (not counted) and is listed until an
// operator stops it.
func TestHolderStatus_incompatibleStaysListed(t *testing.T) {
	host, env, p1 := fakeReattach(t)
	makeIncompatible(host.holder(t, p1.ID))
	m2 := env.manager()
	m2.ReattachHolders()
	st := m2.HolderStatus()
	if st.Count != 0 || len(st.Incompatible) != 1 || st.Incompatible[0].PaneID != p1.ID {
		t.Fatalf("status = %+v, want no pane and one incompatible", st)
	}
	if err := m2.StopHeldElsewhere(p1.ID); err != nil {
		t.Fatal(err)
	}
	if st := m2.HolderStatus(); len(st.Incompatible) != 0 {
		t.Fatalf("still listed after the stop: %+v", st.Incompatible)
	}
}

// StopHeldElsewhere names an unknown pane with a sentinel (the HTTP route
// answers 404 for it).
func TestStopHeldElsewhere_unknownIsErrNoHeldHolder(t *testing.T) {
	m := NewManager(nil, nil, "", nil)
	if err := m.StopHeldElsewhere("p-nope"); !errors.Is(err, ErrNoHeldHolder) {
		t.Fatalf("err = %v, want ErrNoHeldHolder", err)
	}
}

// Phase 5 review low (a): a replayed event is stale only if it is older
// than the newest event that set the agent state, not older than any event
// (a notification moves the last-event time but not the state).
func TestRecordEvent_staleComparedToTheLastStateChange(t *testing.T) {
	p := New("p1", rproto.PaneKindClaude)
	now := time.Now()
	p.RecordEvent(events.Event{Kind: events.KindUserPrompt, At: now})
	p.RecordEvent(events.Event{Kind: events.KindNotification, At: now.Add(2 * time.Second)})
	p.RecordEvent(events.Event{Kind: events.KindStop, At: now.Add(time.Second), Replayed: true})
	if p.AgentState() != rproto.AgentStateIdle {
		t.Fatalf("state = %s, want idle: the stop is newer than the prompt", p.AgentState())
	}
	// Older than the stop that set the state: kept out.
	p.RecordEvent(events.Event{Kind: events.KindPreTool, At: now.Add(500 * time.Millisecond), Replayed: true})
	if p.AgentState() != rproto.AgentStateIdle {
		t.Fatalf("a stale replayed pre_tool moved the state to %s", p.AgentState())
	}
}

// The newest state-change time travels in the meta, so after a crash the
// same rule holds for the spool.
func TestHolderMeta_carriesTheStateChangeTime(t *testing.T) {
	at := time.Now().Add(-time.Second).Truncate(time.Millisecond)
	p := New("p1", rproto.PaneKindClaude)
	p.RecordEvent(events.Event{Kind: events.KindUserPrompt, At: at})
	p.RecordEvent(events.Event{Kind: events.KindNotification, At: at.Add(time.Second)})
	var m holderPaneMeta
	if err := json.Unmarshal(p.holderMeta(nil, "/", nil), &m); err != nil {
		t.Fatal(err)
	}
	if m.StateAtMs != at.UnixMilli() {
		t.Fatalf("meta state_at_ms = %d, want %d", m.StateAtMs, at.UnixMilli())
	}
	if m.LastEventMs != at.Add(time.Second).UnixMilli() {
		t.Fatalf("meta last_event_ms = %d", m.LastEventMs)
	}
}

// Across a restart: the chat was working (a prompt), a notification came
// after it, and the turn's end was spooled with a time between the two.
// After the reattach the chat is idle.
func TestReattach_spooledStopAfterANotificationGoesIdle(t *testing.T) {
	restoreHolderHost(t)
	host := newFakeHolderHost(t)
	dir := withSpool(t, host)
	setPaneHolderHost(host)
	env := newReattachEnv(t, `exec cat`)
	m1 := env.manager()
	p1, err := m1.CreatePane("p1", rproto.PaneKindClaude, 80, 24)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	p1.RecordEvent(events.Event{Kind: events.KindUserPrompt, At: now})
	p1.RecordEvent(events.Event{Kind: events.KindNotification, At: now.Add(2 * time.Second)})
	shutdownAndWait(t, m1)
	spoolLine(t, dir, p1.ID, "stop", now.Add(time.Second), "stop1")
	spoolLine(t, dir, p1.ID, "pre_tool", now.Add(-time.Minute), "stale1")

	m2 := env.manager()
	m2.SetSpoolReplayer((&recordingReplayer{}).replay)
	if res := m2.ReattachHolders(); res.Reattached != 1 {
		t.Fatalf("ReattachHolders = %+v", res)
	}
	p2, _ := m2.PaneByID(p1.ID)
	defer killAndSettle(t, p2)
	if p2.AgentState() != rproto.AgentStateIdle {
		t.Fatalf("state = %s, want idle", p2.AgentState())
	}
	if sp := m2.HolderStatus().Spool; sp.Applied != 2 || sp.Stale != 1 {
		t.Fatalf("spool = %+v, want 2 applied, 1 stale", sp)
	}
}

// Phase 5 review low (b): a drain that races the pane's close does not
// apply the spool to the closed pane.
func TestReplaySpool_skipsAPaneNoLongerRegistered(t *testing.T) {
	host, env, p1 := fakeReattach(t)
	dir := withSpool(t, host)
	m2 := env.manager()
	rr := &recordingReplayer{}
	m2.SetSpoolReplayer(rr.replay)
	m2.ReattachHolders()
	p2, _ := m2.PaneByID(p1.ID)
	if err := m2.DeletePane(p2.ProjectID, p2.ID); err != nil {
		t.Fatal(err)
	}
	if _, ok := m2.PaneByID(p2.ID); ok {
		t.Fatal("pane still registered after delete")
	}
	if err := hookspool.EnsureDir(dir); err != nil {
		t.Fatal(err)
	}
	spoolLine(t, dir, p2.ID, "stop", time.Now(), "late")
	if n := m2.replaySpool(host, p2); n != 0 {
		t.Fatalf("replaySpool applied %d to a closed pane", n)
	}
	if got := rr.got(); len(got) != 0 {
		t.Fatalf("replayer called for a closed pane: %v", got)
	}
	if _, err := os.Stat(filepath.Join(dir, p2.ID+".jsonl")); err != nil {
		t.Fatalf("spool of a closed pane was taken: %v", err)
	}
}

// Review: a holder that does not answer (the "unreachable" case /health
// lists) is still stopped through its scope; it then leaves the list.
func TestStopHeldElsewhere_unreachableStoppedThroughItsScope(t *testing.T) {
	host, env, p1 := fakeReattach(t)
	h := host.holder(t, p1.ID)
	h.mu.Lock()
	h.dialBlocked = true
	h.mu.Unlock()
	m2 := env.manager()
	m2.ReattachHolders()
	if st := m2.HolderStatus(); len(st.Unreachable) != 1 || st.Unreachable[0].PaneID != p1.ID {
		t.Fatalf("unreachable = %+v", st.Unreachable)
	}
	if err := m2.StopHeldElsewhere(p1.ID); err != nil {
		t.Fatalf("StopHeldElsewhere(unreachable) = %v", err)
	}
	host.mu.Lock()
	ended := append([]string(nil), host.ended...)
	host.mu.Unlock()
	want := p1.ID + " fake-" + p1.ID + ".scope final=true"
	found := false
	for _, e := range ended {
		found = found || e == want
	}
	if !found {
		t.Fatalf("scope not stopped: ended = %v, want %q", ended, want)
	}
	if st := m2.HolderStatus(); len(st.Unreachable) != 0 {
		t.Fatalf("still listed: %+v", st.Unreachable)
	}
	if !errors.Is(m2.StopHeldElsewhere(p1.ID), ErrNoHeldHolder) {
		t.Fatal("a second stop must find nothing")
	}
}

// Review M1: when enabling holders fails on a later boot (a dangling holder
// link, a failed probe), the daemon still takes back the chats running in
// holders ("adopt only"); only new chats fall back to daemon-held ptys.
func TestAdoptOnly_reattachesButStartsNoNewHolder(t *testing.T) {
	host, env, p1 := fakeReattach(t)
	setAdoptOnlyHolderHost(host, "no pane holder binary")
	if PaneHoldersEnabled() {
		t.Fatal("adopt-only counts as enabled")
	}
	m2 := env.manager()
	if res := m2.ReattachHolders(); res.Reattached != 1 {
		t.Fatalf("ReattachHolders = %+v, want the chat back", res)
	}
	p2, ok := m2.PaneByID(p1.ID)
	if !ok || !p2.onHolder() {
		t.Fatal("chat not taken back on its holder")
	}
	defer killAndSettle(t, p2)
	p3, err := m2.CreatePane("p1", rproto.PaneKindShell, 80, 24)
	if err != nil {
		t.Fatal(err)
	}
	defer killAndSettle(t, p3)
	if p3.onHolder() {
		t.Fatal("a new chat started on a holder in adopt-only mode")
	}
	st := m2.HolderStatus()
	if st.Enabled || !st.Degraded || st.DegradedReason != "no pane holder binary" || st.Count != 1 || st.Reattached != 1 {
		t.Fatalf("status = %+v, want degraded, 1 holder, 1 reattached", st)
	}
	if st.Scoped {
		t.Fatal("adopt-only reports new chats as scoped")
	}
}

// Review L1: while a held holder is being stopped, its chat still may not be
// resumed, and a second stop is refused, until the cleanup is done.
func TestStopHeldElsewhere_markedStoppingUntilDone(t *testing.T) {
	host, env, p1 := fakeReattach(t)
	h := host.holder(t, p1.ID)
	makeIncompatible(h)
	m2 := env.manager()
	m2.ReattachHolders()
	h.mu.Lock()
	h.dialDelay = 400 * time.Millisecond
	h.mu.Unlock()
	done := make(chan error, 1)
	go func() { done <- m2.StopHeldElsewhere(p1.ID) }()
	time.Sleep(100 * time.Millisecond)
	if m2.heldElsewhereErr(p1.ID) == nil {
		t.Fatal("chat resumable while its holder is still being stopped")
	}
	if err := m2.StopHeldElsewhere(p1.ID); !errors.Is(err, ErrHolderStopInProgress) {
		t.Fatalf("second stop = %v, want ErrHolderStopInProgress", err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if err := m2.heldElsewhereErr(p1.ID); err != nil {
		t.Fatalf("still held after the stop: %v", err)
	}
}
