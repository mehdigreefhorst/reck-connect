package pty

import (
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/rudie-verweij/reck-connect/daemon/internal/sessions"
	"github.com/rudie-verweij/reck-connect/proto"
)

// seedClaudeRow records a previously-live Claude session with the given
// awake flag (nil = a row written before the flag existed) and activity
// time.
func seedClaudeRow(t *testing.T, e *hibEnv, name string, awake *bool, lastActive time.Time) string {
	t.Helper()
	sid := sessions.NewUUID()
	writeFakeTranscript(t, e.projCwd, sid)
	if err := e.store.Upsert("p1", sessions.Entry{
		Kind:         proto.PaneKindClaude,
		SessionID:    sid,
		Name:         name,
		Cwd:          e.projCwd,
		CreatedAt:    lastActive,
		LastActiveAt: lastActive,
		LastPaneID:   "p_ghost_" + name,
		WasLive:      true,
		Awake:        awake,
	}); err != nil {
		t.Fatal(err)
	}
	return sid
}

func boolPtr(v bool) *bool { return &v }

func awakeFlag(t *testing.T, e *hibEnv, sid string) *bool {
	t.Helper()
	entry, ok, err := e.store.Get("p1", sid)
	if err != nil || !ok {
		t.Fatalf("entry %s missing: ok=%v err=%v", sid, ok, err)
	}
	return entry.Awake
}

func TestRestore_AwakeRowsSpawnAndSleepingRowsStayDormant(t *testing.T) {
	e := newHibEnv(t)
	e.mgr.hibernateAfter = testHibernateAfter
	e.mgr.memInfo = func() (uint64, uint64, error) { return 16 << 30, 12 << 30, nil }
	now := time.Now().UTC()
	awakeSID := seedClaudeRow(t, e, "awake", boolPtr(true), now)
	asleepSID := seedClaudeRow(t, e, "asleep", boolPtr(false), now.Add(-time.Minute))

	r := e.mgr.RestoreOrphans(0, 0)
	if r.Restored != 1 || r.Dormant != 1 || r.Failed != 0 {
		t.Fatalf("restore = %+v, want Restored=1 Dormant=1", r)
	}
	e.waitStarts(t, 1)
	if p := paneForSession(e.mgr, awakeSID); p == nil || p.State() != proto.PaneStateRunning {
		t.Fatal("the awake row should come back running")
	}
	if p := paneForSession(e.mgr, asleepSID); p == nil || !p.IsHibernated() {
		t.Fatal("the sleeping row should come back sleeping")
	}
	if a := awakeFlag(t, e, awakeSID); a == nil || !*a {
		t.Fatalf("awake row flag = %v, want true", a)
	}
	if a := awakeFlag(t, e, asleepSID); a == nil || *a {
		t.Fatalf("sleeping row flag = %v, want false", a)
	}
}

func TestRestore_LegacyRowsStayDormant(t *testing.T) {
	e := newHibEnv(t)
	e.mgr.hibernateAfter = testHibernateAfter
	sid := seedClaudeRow(t, e, "legacy", nil, time.Now().UTC())
	r := e.mgr.RestoreOrphans(0, 0)
	if r.Dormant != 1 || r.Restored != 0 {
		t.Fatalf("restore = %+v, want Dormant=1", r)
	}
	time.Sleep(100 * time.Millisecond)
	if got := e.startCount(t); got != 0 {
		t.Fatalf("fake claude starts = %d, want 0", got)
	}
	if p := paneForSession(e.mgr, sid); p == nil || !p.IsHibernated() {
		t.Fatal("legacy row should come back sleeping")
	}
}

func TestShutdown_KeepsAwakeFlag(t *testing.T) {
	e := newHibEnv(t)
	pane, _ := e.claudePane(t, CreatePaneOptions{})
	sid, _ := pane.CurrentSession()
	if a := awakeFlag(t, e, sid); a == nil || !*a {
		t.Fatalf("a spawned pane should be marked awake, got %v", a)
	}
	// What the daemon does on SIGTERM.
	for _, p := range e.mgr.AllPanes() {
		p.Kill()
	}
	waitState(t, pane, proto.PaneStateExited)
	time.Sleep(50 * time.Millisecond)
	if a := awakeFlag(t, e, sid); a == nil || !*a {
		t.Fatalf("after shutdown flag = %v, want still true", a)
	}
}

// The reading does not drop while chats spawn (a new Claude takes a while
// to grow), so the guard budgets from one reading taken at the start:
// (available - 25% of total) / 400 MB chats may spawn.
func TestRestore_MemoryGuardBudgetsFromOneReading(t *testing.T) {
	e := newHibEnv(t)
	e.mgr.hibernateAfter = testHibernateAfter
	var calls atomic.Int32
	const gib = uint64(1) << 30
	e.mgr.memInfo = func() (uint64, uint64, error) {
		calls.Add(1)
		// 16 GiB total, floor 4 GiB; 4.8 GiB available leaves room for two.
		return 16 * gib, 4*gib + 820<<20, nil
	}
	now := time.Now().UTC()
	newest := seedClaudeRow(t, e, "newest", boolPtr(true), now)
	middle := seedClaudeRow(t, e, "middle", boolPtr(true), now.Add(-time.Minute))
	oldest := seedClaudeRow(t, e, "oldest", boolPtr(true), now.Add(-2*time.Minute))

	r := e.mgr.RestoreOrphans(0, 0)
	if r.Restored != 2 || r.Dormant != 1 || r.MemorySlept != 1 {
		t.Fatalf("restore = %+v, want Restored=2 Dormant=1 MemorySlept=1", r)
	}
	e.waitStarts(t, 2)
	for _, sid := range []string{newest, middle} {
		if p := paneForSession(e.mgr, sid); p == nil || p.State() != proto.PaneStateRunning {
			t.Fatalf("row %s (among the newest) should spawn", sid)
		}
	}
	if p := paneForSession(e.mgr, oldest); p == nil || !p.IsHibernated() {
		t.Fatal("the oldest awake row should come back sleeping")
	}
	if n := calls.Load(); n != 1 {
		t.Fatalf("memory read %d times, want once per boot pass", n)
	}
}

func TestRestore_MemoryGuardBelowFloorSpawnsNone(t *testing.T) {
	e := newHibEnv(t)
	e.mgr.hibernateAfter = testHibernateAfter
	e.mgr.memInfo = func() (uint64, uint64, error) { return 1000 << 20, 200 << 20, nil }
	sid := seedClaudeRow(t, e, "awake", boolPtr(true), time.Now().UTC())
	if r := e.mgr.RestoreOrphans(0, 0); r.Restored != 0 || r.MemorySlept != 1 {
		t.Fatalf("restore = %+v, want nothing spawned", r)
	}
	if p := paneForSession(e.mgr, sid); p == nil || !p.IsHibernated() {
		t.Fatal("below the floor the row should come back sleeping")
	}
}

func TestRestore_MemoryGuardSkippedWhenUnreadable(t *testing.T) {
	e := newHibEnv(t)
	e.mgr.hibernateAfter = testHibernateAfter
	e.mgr.memInfo = func() (uint64, uint64, error) { return 0, 0, errors.New("no meminfo") }
	sid := seedClaudeRow(t, e, "awake", boolPtr(true), time.Now().UTC())
	if r := e.mgr.RestoreOrphans(0, 0); r.Restored != 1 {
		t.Fatalf("restore = %+v, want Restored=1", r)
	}
	e.waitStarts(t, 1)
	if p := paneForSession(e.mgr, sid); p == nil || p.State() != proto.PaneStateRunning {
		t.Fatal("without a memory reading the awake row should spawn")
	}
}

func TestParseMemAvailable(t *testing.T) {
	raw := "MemTotal:       16000000 kB\nMemFree:          100000 kB\nMemAvailable:    4000000 kB\n"
	total, avail, err := parseProcMeminfo([]byte(raw))
	if err != nil {
		t.Fatal(err)
	}
	if total != 16000000*1024 || avail != 4000000*1024 {
		t.Fatalf("total=%d avail=%d", total, avail)
	}
	if _, _, err := parseProcMeminfo([]byte("MemTotal: 1 kB\n")); err == nil {
		t.Fatal("missing MemAvailable should be an error")
	}
}
