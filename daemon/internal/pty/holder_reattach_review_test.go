package pty

import (
	"bytes"
	"encoding/json"
	"errors"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/rudie-verweij/reck-connect/daemon/internal/holder/proto"
	rproto "github.com/rudie-verweij/reck-connect/proto"
)

// Review fixes for phase 4 (PR #261) and the phase-3 follow-ups that land
// with it.

// fakeReattach is the usual fixture: a fake holder host, a station env,
// and a first daemon run with one Claude pane, shut down (detached).
func fakeReattach(t *testing.T) (*fakeHolderHost, *reattachEnv, *Pane) {
	t.Helper()
	restoreHolderHost(t)
	host := newFakeHolderHost(t)
	setPaneHolderHost(host)
	env := newReattachEnv(t, `exec cat`)
	m1 := env.manager()
	p1, err := m1.CreatePane("p1", rproto.PaneKindClaude, 80, 24)
	if err != nil {
		t.Fatal(err)
	}
	shutdownAndWait(t, m1)
	return host, env, p1
}

func makeIncompatible(h *fakeHolder) {
	h.mu.Lock()
	h.helloMajor = proto.Major + 7
	h.mu.Unlock()
}

// HIGH: the scan runs once per daemon run, however many callers ask (main
// and the orchestrator's first round both do): a second call dials no
// holder again and reports the first result.
func TestReattach_scanRunsOnce(t *testing.T) {
	host, env, p1 := fakeReattach(t)
	h := host.holder(t, p1.ID)
	makeIncompatible(h)
	m2 := env.manager()
	first := m2.ReattachHolders()
	h.mu.Lock()
	dials := len(h.conns)
	h.mu.Unlock()
	second := m2.ReattachHolders()
	h.mu.Lock()
	again := len(h.conns)
	h.mu.Unlock()
	if again != dials {
		t.Fatalf("second scan dialled again (%d -> %d conns)", dials, again)
	}
	if len(first.Incompatible) != 1 || len(second.Incompatible) != 1 {
		t.Fatalf("results = %+v / %+v", first, second)
	}
	if st := m2.HolderStatus(); st == nil || len(st.Incompatible) != 1 {
		t.Fatalf("HolderStatus = %+v, want one issue (not reported twice)", st)
	}
}

// MEDIUM 1: switched off after being on, the daemon stops every holder
// left in the dir (and cleans up its scope and log), and removes stale
// sockets, so nothing from the earlier run is orphaned or resumed twice.
func TestStopLeftoverHolders_stopsEveryHolderAndCleansUp(t *testing.T) {
	host, env, p1 := fakeReattach(t)
	h := host.holder(t, p1.ID)
	// A second holder whose process is gone: a stale socket.
	m1 := env.manager()
	p2, err := m1.CreatePane("p1", rproto.PaneKindShell, 80, 24)
	if err != nil {
		t.Fatal(err)
	}
	shutdownAndWait(t, m1)
	h2 := host.holder(t, p2.ID)
	h2.mu.Lock()
	h2.stopped = true
	h2.mu.Unlock()
	setPaneHolderHost(nil) // the switch is off now

	m2 := env.manager()
	res := m2.stopLeftoverHolders(host)
	if res.Stopped != 1 || res.Stale != 1 {
		t.Fatalf("stopLeftoverHolders = %+v, want 1 stopped, 1 stale", res)
	}
	if h.count("stop") != 1 {
		t.Fatalf("live holder not stopped: %v", h.calls)
	}
	ended := host.endedCalls()
	for _, want := range []string{
		p1.ID + " fake-" + p1.ID + ".scope final=true",
		p2.ID + " fake-" + p2.ID + ".scope final=true",
	} {
		if !containsString(ended, want) {
			t.Fatalf("holderEnded calls = %q, want %q", ended, want)
		}
	}
	sid, _ := p1.CurrentSession()
	writeFakeTranscript(t, env.dir, sid)
	// RestoreOrphans brings both chats back normally afterwards, each once,
	// on daemon-held ptys: not next to a running holder.
	if r := m2.RestoreOrphans(80, 24); r.Restored+r.Dormant != 2 {
		t.Fatalf("RestoreOrphans = %+v, want both chats back once", r)
	}
	for _, p := range m2.AllPanes() {
		if _, ok := p.backend.(*holderBackend); ok {
			t.Fatalf("pane %s restored on a holder with the switch off", p.ID)
		}
	}
	for _, p := range m2.AllPanes() {
		killAndSettle(t, p)
	}
}

// MEDIUM 2: a chat whose holder this daemon could not take back is not
// resumed by hand either: the resume is refused, naming the holder.
func TestCreatePaneWith_refusesResumeHeldByIncompatibleHolder(t *testing.T) {
	host, env, p1 := fakeReattach(t)
	makeIncompatible(host.holder(t, p1.ID))
	m2 := env.manager()
	m2.ReattachHolders()
	sid, _ := p1.CurrentSession()
	writeFakeTranscript(t, env.dir, sid)
	_, err := m2.CreatePaneWith("p1", rproto.PaneKindClaude, 80, 24, CreatePaneOptions{ResumeSessionID: sid})
	if !errors.Is(err, ErrHeldElsewhere) || !strings.Contains(err.Error(), p1.ID) {
		t.Fatalf("resume of a held chat: err = %v, want ErrHeldElsewhere naming %s", err, p1.ID)
	}
}

// MEDIUM 2: archiving (closing) a project stops the incompatible holders
// of its chats, which frees them to be resumed later.
func TestArchiveProject_stopsItsIncompatibleHolders(t *testing.T) {
	host, env, p1 := fakeReattach(t)
	h := host.holder(t, p1.ID)
	makeIncompatible(h)
	m2 := env.manager()
	m2.ReattachHolders()
	if err := m2.ArchiveProject("p1"); err != nil {
		t.Fatal(err)
	}
	if h.count("stop") != 1 {
		t.Fatalf("incompatible holder of an archived project not stopped: %v", h.calls)
	}
	if m2.heldElsewhereIDs()[p1.ID] {
		t.Fatal("a stopped holder is still held elsewhere")
	}
}

// MEDIUM 3: a reattached backend knows its scope, so a close or sleep stops
// it (and a close removes the log).
func TestReattach_adoptedBackendKnowsItsScope(t *testing.T) {
	host, env, p1 := fakeReattach(t)
	m2 := env.manager()
	if res := m2.ReattachHolders(); res.Reattached != 1 {
		t.Fatalf("ReattachHolders = %+v", res)
	}
	p2, _ := m2.PaneByID(p1.ID)
	if got := holderBackendOf(t, p2).proc.unit; got != "fake-"+p1.ID+".scope" {
		t.Fatalf("adopted backend unit = %q", got)
	}
	if err := m2.DeletePane("p1", p2.ID); err != nil {
		t.Fatal(err)
	}
	waitFor(t, 5*time.Second, "scope cleanup on close", func() bool {
		return containsString(host.endedCalls(), p1.ID+" fake-"+p1.ID+".scope final=true")
	})
}

func TestExecHolderHost_unitFor(t *testing.T) {
	h := &execHolderHost{scope: &systemdScope{prefix: "reck-test-pane-"}}
	if got := h.unitFor("p_1"); got != "reck-test-pane-p_1.scope" {
		t.Fatalf("unitFor = %q", got)
	}
	if got := (&execHolderHost{}).unitFor("p_1"); got != "" {
		t.Fatalf("unitFor without scopes = %q", got)
	}
}

// MEDIUM 3: holders the scan stops, and stale sockets it removes, get their
// scope stopped and their log removed too.
func TestReattach_scanCleansUpStoppedAndStale(t *testing.T) {
	host, env, p1 := fakeReattach(t)
	m1 := env.manager()
	p2, err := m1.CreatePane("p1", rproto.PaneKindShell, 80, 24)
	if err != nil {
		t.Fatal(err)
	}
	shutdownAndWait(t, m1)
	h2 := host.holder(t, p2.ID)
	h2.mu.Lock()
	h2.stopped = true // stale
	h2.mu.Unlock()
	m2 := env.manager("p2") // p1 unknown: its holder is stopped
	res := m2.ReattachHolders()
	if res.Stopped != 1 || res.Stale != 1 {
		t.Fatalf("ReattachHolders = %+v", res)
	}
	ended := host.endedCalls()
	for _, id := range []string{p1.ID, p2.ID} {
		if !containsString(ended, id+" fake-"+id+".scope final=true") {
			t.Fatalf("holderEnded calls = %q, want one for %s", ended, id)
		}
	}
}

// Phase-3 follow-up (a): the scope stop at a holder's end is bounded, so a
// hung bus can't push a sleep past its kill timeout.
func TestHolderEnded_scopeStopIsBounded(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell script")
	}
	dir := t.TempDir()
	ctl := filepath.Join(dir, "systemctl")
	if err := os.WriteFile(ctl, []byte("#!/bin/sh\nexec sleep 30\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	prev := holderScopeEndTimeout
	holderScopeEndTimeout = 200 * time.Millisecond
	t.Cleanup(func() { holderScopeEndTimeout = prev })
	h := &execHolderHost{dir: dir, scope: &systemdScope{ctl: ctl, prefix: "reck-test-pane-"}}
	start := time.Now()
	h.holderEnded(holderProcess{unit: "reck-test-pane-p_1.scope"}, "p_1", false)
	if d := time.Since(start); d > 3*time.Second {
		t.Fatalf("holderEnded took %v on a hung systemctl", d)
	}
}

// Phase-3 follow-up (b): before a retry stops a leftover unit, it checks
// that no holder answers on the pane's socket (a live holder, perhaps one
// just reattached, keeps its scope).
func TestRetryStart_leavesTheScopeOfALiveHolder(t *testing.T) {
	ctl, ctlLog := fakeSystemctl(t, 0)
	dir := shortTempDir(t)
	sock := filepath.Join(dir, "p_1.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			c.Close()
		}
	}()
	h := &execHolderHost{goos: "linux", bin: "/bin/true", dir: dir, scope: &systemdScope{run: "/r", ctl: ctl, prefix: "reck-test-pane-"}}
	_, err = h.retryStart(holderStartRequest{PaneID: "p_1", Argv: []string{"true"}}, holderProcess{unit: "reck-test-pane-p_1.scope"},
		1, errors.New("Unit reck-test-pane-p_1.scope already exists."))
	if err == nil {
		t.Fatal("retryStart went ahead next to a live holder")
	}
	if got := readLines(t, ctlLog); len(got) != 0 {
		t.Fatalf("systemctl called for a live holder's scope: %q", got)
	}
}

// Phase-3 follow-up (c): logs of chats that ended on their own are swept at
// boot, except those of a live holder or a known pane.
func TestSweepHolderLogs_removesOnlyOrphans(t *testing.T) {
	restoreHolderHost(t)
	dir := shortTempDir(t)
	host := &execHolderHost{goos: runtime.GOOS, bin: "/bin/true", dir: dir}
	setPaneHolderHost(host)
	env := newReattachEnv(t, `exec cat`)
	m := env.manager()
	knownID := "p_known0000001"
	p := New("p1", rproto.PaneKindShell)
	p.ID = knownID
	m.mu.Lock()
	m.byID[p.ID] = p
	m.mu.Unlock()
	ln, err := net.Listen("unix", filepath.Join(dir, "p_live00000001.sock"))
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	for _, id := range []string{"p_live00000001", knownID, "p_orphan000001"} {
		if err := os.WriteFile(filepath.Join(dir, id+".log"), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if n := m.SweepHolderLogs(); n != 1 {
		t.Fatalf("SweepHolderLogs removed %d logs, want 1", n)
	}
	for id, want := range map[string]bool{"p_live00000001": true, knownID: true, "p_orphan000001": false} {
		_, err := os.Stat(filepath.Join(dir, id+".log"))
		if (err == nil) != want {
			t.Fatalf("%s.log present=%v, want %v", id, err == nil, want)
		}
	}
}

// Phase-3 follow-up (c): closing a pane whose chat already ended on its own
// (no running holder) still removes its log.
func TestDeletePane_exitedHolderPaneLogRemoved(t *testing.T) {
	restoreHolderHost(t)
	host := newFakeHolderHost(t)
	setPaneHolderHost(host)
	env := newReattachEnv(t, `exec cat`)
	m := env.manager()
	p, err := m.CreatePane("p1", rproto.PaneKindShell, 80, 24)
	if err != nil {
		t.Fatal(err)
	}
	settled := exitSettled(p)
	host.holder(t, p.ID).exitWith(0)
	<-settled
	if err := m.DeletePane("p1", p.ID); err != nil {
		t.Fatal(err)
	}
	if !containsString(host.endedCalls(), p.ID+"  final=true") {
		t.Fatalf("holderEnded calls = %q, want a final cleanup for %s", host.endedCalls(), p.ID)
	}
}

// LOW 1: a reattached pane's launch env is only what the resolver gives
// back; nothing else in the meta's env is trusted.
func TestReattach_launchEnvIsOnlyResolvedRefs(t *testing.T) {
	restoreHolderHost(t)
	host := newFakeHolderHost(t)
	setPaneHolderHost(host)
	env := newReattachEnv(t, `exec cat`)
	m1 := env.manager()
	p1, err := m1.CreatePaneWith("p1", rproto.PaneKindClaude, 80, 24, CreatePaneOptions{
		ExtraEnv: []string{"RECK_ORCH_TOKEN=tok", "KEEP=1"},
	})
	if err != nil {
		t.Fatal(err)
	}
	shutdownAndWait(t, m1)
	m2 := env.manager()
	m2.SetHolderEnvResolver(func(_, _, name, digest string) (string, bool) {
		return "tok", name == "RECK_ORCH_TOKEN" && digest == EnvDigest("tok")
	})
	if res := m2.ReattachHolders(); res.Reattached != 1 {
		t.Fatalf("ReattachHolders = %+v", res)
	}
	p2, _ := m2.PaneByID(p1.ID)
	if got := p2.launchEnvCopy(); len(got) != 1 || got[0] != "RECK_ORCH_TOKEN=tok" {
		t.Fatalf("launch env = %q, want only the resolved token", got)
	}
}

// LOW 1: a meta whose cwd lies outside its project is not taken back.
func TestReattach_cwdOutsideProjectStopped(t *testing.T) {
	host, env, p1 := fakeReattach(t)
	h := host.holder(t, p1.ID)
	_, _, raw, _, _, _, _ := h.snapshot()
	var mm holderPaneMeta
	if err := json.Unmarshal(raw, &mm); err != nil {
		t.Fatal(err)
	}
	mm.Cwd = "/etc"
	tampered, _ := json.Marshal(mm)
	h.mu.Lock()
	h.meta = tampered
	h.mu.Unlock()
	m2 := env.manager()
	if res := m2.ReattachHolders(); res.Stopped != 1 || res.Reattached != 0 {
		t.Fatalf("ReattachHolders = %+v, want the holder stopped", res)
	}
}

// LOW 2: the scan dials only real sockets, never a symlink or a file.
func TestHolderSockets_skipsNonSocketsAndSymlinks(t *testing.T) {
	dir := shortTempDir(t)
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	real := filepath.Join(dir, "p_real00000001.sock")
	ln, err := net.Listen("unix", real)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	if err := os.WriteFile(filepath.Join(dir, "p_file00000001.sock"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(real, filepath.Join(dir, "p_link00000001.sock")); err != nil {
		t.Fatal(err)
	}
	got, err := (&execHolderHost{dir: dir}).holderSockets()
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0] != real {
		t.Fatalf("holderSockets = %q, want only %s", got, real)
	}
}

// LOW 3: set-meta goes out in the background, latest wins, so a holder that
// stopped reading can't block a hook POST.
func TestPushHolderMeta_asyncLatestWins(t *testing.T) {
	restoreHolderHost(t)
	host := newFakeHolderHost(t)
	setPaneHolderHost(host)
	env := newReattachEnv(t, `exec cat`)
	m := env.manager()
	p, err := m.CreatePane("p1", rproto.PaneKindClaude, 80, 24)
	if err != nil {
		t.Fatal(err)
	}
	h := host.holder(t, p.ID)
	t.Cleanup(func() { killAndSettle(t, p) })
	time.Sleep(100 * time.Millisecond) // the start's own meta pushes settle
	before := h.count("set-meta")
	gate := make(chan struct{})
	h.mu.Lock()
	h.metaGate = gate
	h.mu.Unlock()
	sid, _ := p.CurrentSession()
	start := time.Now()
	for _, s := range []string{"a", "b", "c", "d"} {
		p.setSession(sid, "name-"+s) // pushes the meta
	}
	if d := time.Since(start); d > time.Second {
		t.Fatalf("pushHolderMeta blocked for %v on a stalled holder", d)
	}
	close(gate)
	waitFor(t, 2*time.Second, "latest meta", func() bool {
		_, _, raw, _, _, _, _ := h.snapshot()
		var mm holderPaneMeta
		_ = json.Unmarshal(raw, &mm)
		return mm.SessionName == "name-d"
	})
	time.Sleep(100 * time.Millisecond)
	if n := h.count("set-meta") - before; n > 2 {
		t.Fatalf("%d set-meta frames for 4 quick changes; want the stale ones skipped", n)
	}
}

// LOW 3: shutdown does not hang on a holder that stopped reading.
func TestShutdownPanes_boundedOnStalledHolder(t *testing.T) {
	restoreHolderHost(t)
	host := newFakeHolderHost(t)
	setPaneHolderHost(host)
	setMetaWriteTimeoutForTest(t, 200*time.Millisecond)
	env := newReattachEnv(t, `exec cat`)
	m := env.manager()
	p, err := m.CreatePane("p1", rproto.PaneKindClaude, 80, 24)
	if err != nil {
		t.Fatal(err)
	}
	h := host.holder(t, p.ID)
	h.mu.Lock()
	h.metaGate = make(chan struct{}) // never opened
	h.mu.Unlock()
	start := time.Now()
	m.ShutdownPanes()
	if d := time.Since(start); d > 2*time.Second {
		t.Fatalf("ShutdownPanes took %v on a stalled holder", d)
	}
}

// LOW 4: a meta over its cap is warned about once per pane, not on every
// push.
func TestHolderMeta_tooLargeWarnsOnce(t *testing.T) {
	var buf bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelWarn})))
	t.Cleanup(func() { slog.SetDefault(prev) })
	p := New("p1", rproto.PaneKindClaude)
	argv := []string{strings.Repeat("x", holderMetaLimit+1)}
	for i := 0; i < 3; i++ {
		if p.holderMeta(argv, "/", nil) == nil {
			t.Fatal("no meta")
		}
	}
	if n := strings.Count(buf.String(), "too large"); n != 1 {
		t.Fatalf("%d warnings, want 1:\n%s", n, buf.String())
	}
}

// LOW 6: a shutdown that finds the connection down (a reconnect in
// progress) keeps the final meta and sends it first on the next attach.
func TestDetach_duringReconnectSendsFinalMetaOnAttach(t *testing.T) {
	restoreHolderHost(t)
	host := newFakeHolderHost(t)
	setPaneHolderHost(host)
	env := newReattachEnv(t, `exec cat`)
	m := env.manager()
	p, err := m.CreatePane("p1", rproto.PaneKindClaude, 80, 24)
	if err != nil {
		t.Fatal(err)
	}
	h := host.holder(t, p.ID)
	hb := holderBackendOf(t, p)
	h.mu.Lock()
	h.dialBlocked = true
	h.mu.Unlock()
	h.crashConn()
	waitFor(t, 2*time.Second, "connection down", func() bool {
		hb.mu.Lock()
		defer hb.mu.Unlock()
		return hb.conn == nil
	})
	final := []byte(`{"v":1,"final":true}`)
	go hb.detach(final)
	time.Sleep(100 * time.Millisecond)
	h.mu.Lock()
	h.dialBlocked = false
	h.mu.Unlock()
	waitFor(t, 5*time.Second, "final meta delivered, then detach", func() bool {
		calls, _, meta, _, _, _, _ := h.snapshot()
		return bytes.Equal(meta, final) && lastIndex(calls, "detach") > lastIndex(calls, "set-meta")
	})
}

// LOW 7: holders are dialled in parallel at boot.
func TestReattach_dialsInParallel(t *testing.T) {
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
	m2 := env.manager()
	start := time.Now()
	res := m2.ReattachHolders()
	if res.Reattached != n {
		t.Fatalf("ReattachHolders = %+v", res)
	}
	if d := time.Since(start); d > n*delay/2 {
		t.Fatalf("scan of %d holders took %v; dials are serial", n, d)
	}
	for _, p := range m2.AllPanes() {
		killAndSettle(t, p)
	}
}

// LOW 8: a holder whose stop failed when the user closed (or put to sleep)
// its chat is stopped at boot, not revived.
func TestReattach_closedOrUserSleptChatIsStopped(t *testing.T) {
	for _, tc := range []struct {
		name string
		mark func(env *reattachEnv, sid string) error
	}{
		{"closed", func(env *reattachEnv, sid string) error { return env.store.SetLive("p1", sid, false) }},
		{"asleep by user", func(env *reattachEnv, sid string) error {
			if err := env.store.SetAwake("p1", sid, false); err != nil {
				return err
			}
			return env.store.SetAsleep("p1", sid, rproto.SleepRecord{SleptAt: time.Now(), Reason: rproto.SleepReasonUser})
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			host, env, p1 := fakeReattach(t)
			sid, _ := p1.CurrentSession()
			if err := tc.mark(env, sid); err != nil {
				t.Fatal(err)
			}
			m2 := env.manager()
			res := m2.ReattachHolders()
			if res.Stopped != 1 || res.Reattached != 0 {
				t.Fatalf("ReattachHolders = %+v, want the holder stopped", res)
			}
			if host.holder(t, p1.ID).count("stop") != 1 {
				t.Fatal("holder not stopped")
			}
		})
	}
}

func holderBackendOf(t *testing.T, p *Pane) *holderBackend {
	t.Helper()
	p.mu.Lock()
	defer p.mu.Unlock()
	hb, ok := p.backend.(*holderBackend)
	if !ok {
		t.Fatalf("pane %s backend = %T", p.ID, p.backend)
	}
	return hb
}

func setMetaWriteTimeoutForTest(t *testing.T, d time.Duration) {
	t.Helper()
	prev := holderMetaWriteTimeoutNs.Swap(int64(d))
	t.Cleanup(func() { holderMetaWriteTimeoutNs.Store(prev) })
}
