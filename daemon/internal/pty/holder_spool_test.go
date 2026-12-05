package pty

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/rudie-verweij/reck-connect/daemon/internal/events"
	"github.com/rudie-verweij/reck-connect/daemon/internal/hookspool"
	"github.com/rudie-verweij/reck-connect/daemon/internal/sessions"
	rproto "github.com/rudie-verweij/reck-connect/proto"
)

// Phase 5: hook events a chat fired while no daemon was up are replayed
// after the chat is taken back.

// spoolDir is the fake host's spool dir (the real one is <holder dir>/spool).
func (f *fakeHolderHost) spoolDir() (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.spool == "" {
		return "", errors.New("no spool dir")
	}
	return f.spool, nil
}

func withSpool(t *testing.T, host *fakeHolderHost) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "holders", hookspool.DirName)
	host.mu.Lock()
	host.spool = dir
	host.mu.Unlock()
	return dir
}

func spoolLine(t *testing.T, dir, paneID, kind string, at time.Time, nonce string) {
	t.Helper()
	if err := hookspool.EnsureDir(dir); err != nil {
		t.Fatal(err)
	}
	route := hookspool.RouteAgentEvent
	if kind == "" {
		route = hookspool.RouteUsageSample
	}
	e := hookspool.Entry{V: hookspool.Version, AtMs: at.UnixMilli(), PaneID: paneID, Route: route, Kind: kind,
		Agent: "claude-code", Path: "/panes/" + paneID + "/" + route, Body: `{"project_id":"p1"}`,
		Sig: strings.Repeat("a", 64), Ts: "1", Nonce: nonce}
	b, _ := json.Marshal(e)
	path, _ := hookspool.Path(dir, paneID)
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, err := f.Write(append(b, '\n')); err != nil {
		t.Fatal(err)
	}
}

// recordingReplayer applies agent events as the HTTP server would
// (RecordEvent) and records what it was given.
type recordingReplayer struct {
	mu    sync.Mutex
	calls [][]string
}

func (r *recordingReplayer) replay(p *Pane, es []hookspool.Entry) int {
	var nonces []string
	for _, e := range es {
		nonces = append(nonces, e.Nonce)
		if e.Route == hookspool.RouteAgentEvent {
			p.RecordEvent(events.Event{ID: events.NewID(), PaneID: p.ID, ProjectID: p.ProjectID, Agent: e.Agent,
				Kind: events.Kind(e.Kind), At: time.UnixMilli(e.AtMs).UTC(), Replayed: true})
		}
	}
	r.mu.Lock()
	r.calls = append(r.calls, nonces)
	r.mu.Unlock()
	return len(es)
}

func (r *recordingReplayer) got() [][]string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([][]string(nil), r.calls...)
}

func TestReattach_replaysTheSpoolAndTheStoplightGoesIdle(t *testing.T) {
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
	p1.RecordEvent(events.Event{Kind: events.KindUserPrompt, At: time.Now()})
	if p1.AgentState() != rproto.AgentStateWorking {
		t.Fatalf("state = %s", p1.AgentState())
	}
	lastLive := time.Now()
	shutdownAndWait(t, m1)

	// While no daemon is up: a stale line (older than the last event the
	// daemon saw) and the turn's end.
	spoolLine(t, dir, p1.ID, "stop", lastLive.Add(2*time.Second), "stop1")
	spoolLine(t, dir, p1.ID, "pre_tool", lastLive.Add(time.Second), "tool1")
	spoolLine(t, dir, p1.ID, "user_prompt", lastLive.Add(-time.Minute), "stale")

	m2 := env.manager()
	rr := &recordingReplayer{}
	m2.SetSpoolReplayer(rr.replay)
	if res := m2.ReattachHolders(); res.Reattached != 1 {
		t.Fatalf("ReattachHolders = %+v", res)
	}
	p2, _ := m2.PaneByID(p1.ID)
	if got := rr.got(); len(got) != 1 || strings.Join(got[0], ",") != "stale,tool1,stop1" {
		t.Fatalf("replayed %v, want [stale,tool1,stop1] (in order; the stale one for its side effects only)", got)
	}
	if p2.AgentState() != rproto.AgentStateIdle {
		t.Fatalf("agent state after replay = %s, want idle", p2.AgentState())
	}
	if left, _ := filepath.Glob(filepath.Join(dir, "*")); len(left) != 0 {
		t.Fatalf("spool left after replay: %v", left)
	}

	// Lines spooled while this daemon was still booting are taken by the
	// late drain, once.
	spoolLine(t, dir, p1.ID, "user_prompt", lastLive.Add(3*time.Second), "late")
	if n := m2.DrainHolderSpools(); n != 1 {
		t.Fatalf("DrainHolderSpools = %d, want 1", n)
	}
	if n := m2.DrainHolderSpools(); n != 0 {
		t.Fatalf("second drain = %d", n)
	}
	if got := rr.got(); len(got) != 2 || strings.Join(got[1], ",") != "late" {
		t.Fatalf("replayed %v", got)
	}
	killAndSettle(t, p2)
}

// The last event time travels in the meta, so a crash (no final snapshot)
// still knows which spooled lines are stale.
func TestHolderMeta_carriesTheLastEventTime(t *testing.T) {
	at := time.Now().Add(-time.Second).Truncate(time.Millisecond)
	p := New("p1", rproto.PaneKindClaude)
	p.RecordEvent(events.Event{Kind: events.KindStop, At: at})
	var m holderPaneMeta
	if err := json.Unmarshal(p.holderMeta(nil, "/", nil), &m); err != nil {
		t.Fatal(err)
	}
	if m.LastEventMs != at.UnixMilli() {
		t.Fatalf("meta last_event_ms = %d, want %d", m.LastEventMs, at.UnixMilli())
	}
	// An older (replayed) event never moves it back.
	p.RecordEvent(events.Event{Kind: events.KindUserPrompt, At: at.Add(-time.Hour), Replayed: true})
	if got := p.lastEventMs.Load(); got != at.UnixMilli() {
		t.Fatalf("last event moved back to %d", got)
	}
}

// No replayer installed (a daemon that can't apply events): the spool is
// left for one that can.
func TestReattach_withoutReplayerLeavesTheSpool(t *testing.T) {
	host, env, p1 := fakeReattach(t)
	dir := withSpool(t, host)
	spoolLine(t, dir, p1.ID, "stop", time.Now(), "s")
	m2 := env.manager()
	if res := m2.ReattachHolders(); res.Reattached != 1 {
		t.Fatalf("ReattachHolders = %+v", res)
	}
	path, _ := hookspool.Path(dir, p1.ID)
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("spool taken without a replayer: %v", err)
	}
	p2, _ := m2.PaneByID(p1.ID)
	killAndSettle(t, p2)
}

// Holder panes get RECK_EVENT_SPOOL naming their own spool; nothing else
// in their env changes.
func TestStartHolder_envNamesThePaneSpool(t *testing.T) {
	restoreHolderHost(t)
	host := newFakeHolderHost(t)
	dir := withSpool(t, host)
	setPaneHolderHost(host)
	env := newReattachEnv(t, `exec cat`)
	m := env.manager()
	p, err := m.CreatePane("p1", rproto.PaneKindClaude, 80, 24)
	if err != nil {
		t.Fatal(err)
	}
	defer killAndSettle(t, p)
	reqs := host.startRequests()
	if len(reqs) != 1 {
		t.Fatalf("starts = %d", len(reqs))
	}
	want := hookspool.EnvVar + "=" + filepath.Join(dir, p.ID+".jsonl")
	n := 0
	for _, kv := range reqs[0].Env {
		if strings.HasPrefix(kv, hookspool.EnvVar+"=") {
			n++
			if kv != want {
				t.Fatalf("env %q, want %q", kv, want)
			}
		}
		if strings.HasPrefix(kv, "DAEMON_TOKEN=") {
			t.Fatal("DAEMON_TOKEN in a holder pane's env")
		}
	}
	if n != 1 {
		t.Fatalf("%s set %d times", hookspool.EnvVar, n)
	}
	fi, err := os.Stat(dir)
	if err != nil || fi.Mode().Perm() != 0o700 {
		t.Fatalf("spool dir = %v, %v; want 0700", fi, err)
	}
	// The meta's launch env (what a wake reuses) does not carry it.
	var meta holderPaneMeta
	_, b := p.currentHolderMeta()
	if err := json.Unmarshal(b, &meta); err != nil {
		t.Fatal(err)
	}
	for _, kv := range meta.LaunchEnv {
		if strings.HasPrefix(kv, hookspool.EnvVar+"=") {
			t.Fatal("spool path in the meta's launch env")
		}
	}
}

// Switch off: a pane's child never sees RECK_EVENT_SPOOL, even if the
// daemon's own env has it.
func TestDirectPane_noSpoolEnv(t *testing.T) {
	restoreHolderHost(t)
	setPaneHolderHost(nil)
	t.Setenv(hookspool.EnvVar, "/tmp/should-not-leak.jsonl")
	p, err := Spawn("p1", rproto.PaneKindShell, []string{"/bin/sh", "-c", `echo "SPOOL=[${` + hookspool.EnvVar + `:-none}]"; sleep 5`}, t.TempDir(), 80, 24, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer killAndSettle(t, p)
	waitFor(t, 5*time.Second, "child output", func() bool { return strings.Contains(string(p.ReplayTail(4096)), "SPOOL=[") })
	if out := string(p.ReplayTail(4096)); !strings.Contains(out, "SPOOL=[none]") {
		t.Fatalf("direct pane env carries the spool: %q", out)
	}
}

// The boot sweep removes spools of panes that no longer exist and keeps
// the rest.
func TestSweepHolderSpools_removesOnlyOrphans(t *testing.T) {
	host, env, p1 := fakeReattach(t)
	dir := withSpool(t, host)
	spoolLine(t, dir, p1.ID, "stop", time.Now(), "keep")
	spoolLine(t, dir, "p_gone00000000", "stop", time.Now(), "gone")
	m2 := env.manager()
	m2.ReattachHolders() // no replayer: p1's spool stays
	if n := m2.sweepHolderSpools(host); n != 1 {
		t.Fatalf("sweep removed %d, want 1", n)
	}
	if _, err := os.Stat(filepath.Join(dir, p1.ID+".jsonl")); err != nil {
		t.Fatalf("live pane's spool removed: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "p_gone00000000.jsonl")); !os.IsNotExist(err) {
		t.Fatalf("orphan spool kept: %v", err)
	}
	p2, _ := m2.PaneByID(p1.ID)
	killAndSettle(t, p2)
}

// M3: an event older than the last one the pane saw is still applied for
// its side effects (event log, session bookkeeping) but does not move the
// agent state back.
func TestRecordEvent_staleReplayedEventKeepsTheState(t *testing.T) {
	p := New("p1", rproto.PaneKindClaude)
	now := time.Now()
	p.RecordEvent(events.Event{Kind: events.KindUserPrompt, At: now})
	p.RecordEvent(events.Event{Kind: events.KindStop, At: now.Add(-time.Second), Replayed: true})
	if p.AgentState() != rproto.AgentStateWorking {
		t.Fatalf("a stale replayed stop moved the state to %s", p.AgentState())
	}
	if n := len(p.EventLog().Snapshot()); n != 2 {
		t.Fatalf("event log has %d events, want both", n)
	}
	// A fresh replayed event does move it.
	p.RecordEvent(events.Event{Kind: events.KindStop, At: now.Add(time.Second), Replayed: true})
	if p.AgentState() != rproto.AgentStateIdle {
		t.Fatalf("state = %s, want idle", p.AgentState())
	}
}

// M3 + L3: every spooled event reaches the replayer (stale ones too, for
// their side effects), and of the usage samples only the newest.
func TestReplaySpool_passesStaleEventsAndNewestUsage(t *testing.T) {
	host, env, p1 := fakeReattach(t)
	dir := withSpool(t, host)
	base := time.Now()
	spoolLine(t, dir, p1.ID, "", base.Add(time.Second), "u1")
	spoolLine(t, dir, p1.ID, "session_start", base.Add(-time.Hour), "old")
	spoolLine(t, dir, p1.ID, "", base.Add(2*time.Second), "u2")
	spoolLine(t, dir, p1.ID, "stop", base.Add(3*time.Second), "stop")
	m2 := env.manager()
	rr := &recordingReplayer{}
	m2.SetSpoolReplayer(rr.replay)
	m2.ReattachHolders()
	if got := rr.got(); len(got) != 1 || strings.Join(got[0], ",") != "old,u2,stop" {
		t.Fatalf("replayed %v, want [old,u2,stop]", got)
	}
	p2, _ := m2.PaneByID(p1.ID)
	killAndSettle(t, p2)
}

// M2: a live event from a holder pane drains its spool (when it has one).
func TestDrainSpoolAfterLiveEvent(t *testing.T) {
	host, env, p1 := fakeReattach(t)
	dir := withSpool(t, host)
	m2 := env.manager()
	rr := &recordingReplayer{}
	m2.SetSpoolReplayer(rr.replay)
	m2.ReattachHolders()
	p2, _ := m2.PaneByID(p1.ID)
	defer killAndSettle(t, p2)
	m2.DrainSpoolAfterLiveEvent(p2) // no spool: nothing to do
	spoolLine(t, dir, p1.ID, "stop", time.Now(), "timedout")
	m2.DrainSpoolAfterLiveEvent(p2)
	waitFor(t, 5*time.Second, "drain after a live event", func() bool { return len(rr.got()) == 1 })
	if got := rr.got(); strings.Join(got[0], ",") != "timedout" {
		t.Fatalf("replayed %v", got)
	}
}

// M2: when the last event time moves on, the holder meta follows (soon),
// even with no agent-state change, so a crash later knows it.
func TestLastEventTime_pushedToTheHolderMeta(t *testing.T) {
	restoreHolderHost(t)
	host := newFakeHolderHost(t)
	setPaneHolderHost(host)
	env := newReattachEnv(t, `exec cat`)
	m := env.manager()
	p, err := m.CreatePane("p1", rproto.PaneKindClaude, 80, 24)
	if err != nil {
		t.Fatal(err)
	}
	defer killAndSettle(t, p)
	at := time.Now().Truncate(time.Millisecond)
	p.RecordEvent(events.Event{Kind: events.KindNotification, At: at})
	h := host.holder(t, p.ID)
	waitFor(t, 5*time.Second, "meta with the last event time", func() bool {
		h.mu.Lock()
		b := append([]byte(nil), h.meta...)
		h.mu.Unlock()
		var meta holderPaneMeta
		return json.Unmarshal(b, &meta) == nil && meta.LastEventMs == at.UnixMilli()
	})
}

// L4: with several live rows on the pane, the session switched to last
// (newest activity) is the one adopted.
func TestReattach_switchedSessionPrefersNewest(t *testing.T) {
	_, env, p1 := fakeReattach(t)
	oldSID, _ := p1.CurrentSession()
	now := time.Now().UTC()
	for i, sid := range []string{"22222222-0000-0000-0000-000000000001", "22222222-0000-0000-0000-000000000002", "22222222-0000-0000-0000-000000000003"} {
		at := now.Add(time.Duration([]int{-2, 0, -1}[i]) * time.Minute)
		if err := env.store.Upsert("p1", sessions.Entry{Kind: rproto.PaneKindClaude, SessionID: sid, Cwd: env.dir,
			CreatedAt: at, LastActiveAt: at, LastPaneID: p1.ID, WasLive: true, Awake: awakeTrue()}); err != nil {
			t.Fatal(err)
		}
	}
	if err := env.store.SetLive("p1", oldSID, false); err != nil {
		t.Fatal(err)
	}
	m2 := env.manager()
	if res := m2.ReattachHolders(); res.Reattached != 1 {
		t.Fatalf("ReattachHolders = %+v", res)
	}
	p2, _ := m2.PaneByID(p1.ID)
	defer killAndSettle(t, p2)
	if sid, _ := p2.CurrentSession(); sid != "22222222-0000-0000-0000-000000000002" {
		t.Fatalf("adopted %s, want the newest row", sid)
	}
}
