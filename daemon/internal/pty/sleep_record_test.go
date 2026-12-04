package pty

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/rudie-verweij/reck-connect/proto"
)

func lastSleep(t *testing.T, e *hibEnv, p *Pane) *proto.SleepRecord {
	t.Helper()
	sid, _ := p.CurrentSession()
	return lastSleepOf(t, e, sid)
}

func lastSleepOf(t *testing.T, e *hibEnv, sid string) *proto.SleepRecord {
	t.Helper()
	entry, ok, err := e.store.Get("p1", sid)
	if err != nil || !ok {
		t.Fatalf("entry %s missing: ok=%v err=%v", sid, ok, err)
	}
	return entry.LastSleep
}

// captureLog sends slog's default output to a buffer for the test.
func captureLog(t *testing.T) *bytes.Buffer {
	t.Helper()
	var buf bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&buf, &slog.HandlerOptions{Level: slog.LevelInfo})))
	t.Cleanup(func() { slog.SetDefault(prev) })
	return &buf
}

// logLines returns the JSON log records whose msg is msg.
func logLines(t *testing.T, buf *bytes.Buffer, msg string) []map[string]any {
	t.Helper()
	var out []map[string]any
	for _, line := range strings.Split(buf.String(), "\n") {
		if line == "" {
			continue
		}
		var rec map[string]any
		if err := json.Unmarshal([]byte(line), &rec); err != nil {
			continue
		}
		if rec["msg"] == msg {
			out = append(out, rec)
		}
	}
	return out
}

func TestPick_Reason(t *testing.T) {
	chats := []SleepCandidate{cand("a", 90, 300), cand("b", 60, 300)}
	cases := []struct {
		name string
		in         pickParams
		want       proto.SleepReason
		makingRoom bool
		reclaiming bool
		targetPct  int
	}{
		{"below the floor", pickParams{mem: MemInfo{Total: 1000, Available: 200}, floorPct: 25}, proto.SleepReasonMemoryFloor, false, false, 25},
		{"over budget only", pickParams{mem: MemInfo{Total: 1000, Available: 900}, floorPct: 25, budget: 500}, proto.SleepReasonMemoryBudget, false, false, 0},
		{"both: the floor wins", pickParams{mem: MemInfo{Total: 1000, Available: 200}, floorPct: 25, budget: 500}, proto.SleepReasonMemoryFloor, false, false, 25},
		{"still reclaiming", pickParams{mem: MemInfo{Total: 1000, Available: 270}, floorPct: 25, hysteresisPts: 5, reclaiming: true}, proto.SleepReasonMemoryFloor, false, true, 30},
		{"room for a new chat", pickParams{mem: MemInfo{Total: 1000, Available: 260}, floorPct: 25, need: 40}, proto.SleepReasonMemoryFloor, true, false, 25},
		{"budget room for a new chat", pickParams{mem: MemInfo{Total: 1000, Available: 900}, floorPct: 25, budget: 620, need: 40}, proto.SleepReasonMemoryBudget, true, false, 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tc.in.chats = chats
			tc.in.now = t0
			got := pick(tc.in)
			if len(got.ids) == 0 {
				t.Fatalf("nothing picked: %+v", got)
			}
			if got.reason != tc.want {
				t.Fatalf("reason = %q, want %q", got.reason, tc.want)
			}
			if got.makingRoom != tc.makingRoom || got.reclaiming != tc.reclaiming || got.targetPct != tc.targetPct {
				t.Fatalf("making_room=%v reclaiming=%v target=%d, want %v %v %d",
					got.makingRoom, got.reclaiming, got.targetPct, tc.makingRoom, tc.reclaiming, tc.targetPct)
			}
		})
	}
}

func TestSweep_RecordsMemoryFloor(t *testing.T) {
	buf := captureLog(t)
	e := newHibEnv(t)
	e.mgr.hibernateAfter = testHibernateAfter
	withRSS(e.mgr, 410<<20)
	a, _ := e.claudePane(t, CreatePaneOptions{})
	age(t, e, a, 2*time.Hour)
	withMemory(e.mgr, MemInfo{Total: 16 << 30, Available: 3 << 30}) // 18.75%
	before := time.Now()
	if n := e.mgr.hibernateSweep(time.Now()); n != 1 {
		t.Fatalf("slept %d, want 1", n)
	}
	rec := lastSleep(t, e, a)
	if rec == nil {
		t.Fatal("no sleep record")
	}
	if rec.Reason != proto.SleepReasonMemoryFloor {
		t.Fatalf("reason = %q", rec.Reason)
	}
	if rec.AvailableMB != 3<<10 || rec.TotalMB != 16<<10 || rec.FloorPercent != 25 {
		t.Fatalf("memory numbers = %+v", rec)
	}
	if rec.MakingRoom || rec.Reclaiming || rec.TargetPercent != 30 {
		t.Fatalf("below the floor itself: %+v", rec)
	}
	if rec.PaneRSSMB != 410 || rec.ChatsMB != 410 || rec.BudgetMB != 0 || rec.NeedMB != 0 {
		t.Fatalf("chat numbers = %+v", rec)
	}
	if rec.IdleSeconds < 7100 || rec.IdleSeconds > 7300 {
		t.Fatalf("idle = %ds, want about 2h", rec.IdleSeconds)
	}
	if rec.SleptAt.Before(before.Add(-time.Second)) || rec.WokeAt != nil {
		t.Fatalf("times = %+v", rec)
	}

	chats := logLines(t, buf, "sleep: chat put to sleep")
	if len(chats) != 1 || chats[0]["reason"] != "memory_floor" || chats[0]["level"] != "INFO" {
		t.Fatalf("per-chat log lines = %v", chats)
	}
	sweeps := logLines(t, buf, "sleep: sweep")
	if len(sweeps) != 1 || sweeps[0]["slept"] != float64(1) || sweeps[0]["reason"] != "memory_floor" {
		t.Fatalf("sweep log lines = %v", sweeps)
	}
}

func TestSweep_RecordsMemoryBudget(t *testing.T) {
	e := newHibEnv(t)
	e.mgr.hibernateAfter = testHibernateAfter
	withMemory(e.mgr, plentyOfMemory)
	withRSS(e.mgr, 300<<20)
	a, _ := e.claudePane(t, CreatePaneOptions{})
	b, _ := e.claudePane(t, CreatePaneOptions{})
	age(t, e, a, time.Hour)
	age(t, e, b, 30*time.Minute)
	e.mgr.memSleep.budgetMB.Store(512)
	if n := e.mgr.hibernateSweep(time.Now()); n != 1 {
		t.Fatalf("slept %d, want 1", n)
	}
	rec := lastSleep(t, e, a)
	if rec == nil || rec.Reason != proto.SleepReasonMemoryBudget {
		t.Fatalf("record = %+v, want memory_budget", rec)
	}
	if rec.BudgetMB != 512 || rec.ChatsMB != 600 || rec.PaneRSSMB != 300 {
		t.Fatalf("numbers = %+v", rec)
	}
	if lastSleep(t, e, b) != nil {
		t.Fatal("the chat left awake has no record")
	}
}

func TestMakeRoom_RecordsNeed(t *testing.T) {
	e := newHibEnv(t)
	e.mgr.hibernateAfter = testHibernateAfter
	withMemory(e.mgr, MemInfo{Total: 10 << 30, Available: 2867 << 20})
	withRSS(e.mgr, 1<<30)
	a, _ := e.claudePane(t, CreatePaneOptions{})
	age(t, e, a, time.Hour)
	e.claudePane(t, CreatePaneOptions{})
	rec := lastSleep(t, e, a)
	if rec == nil || rec.Reason != proto.SleepReasonMemoryFloor || rec.NeedMB != 400 || !rec.MakingRoom || rec.Reclaiming {
		t.Fatalf("record = %+v, want memory_floor, making room for 400", rec)
	}
}

func TestHibernatePane_RecordsOther(t *testing.T) {
	e := newHibEnv(t)
	pane, _ := e.claudePane(t, CreatePaneOptions{})
	if err := e.mgr.HibernatePane(pane.ID); err != nil {
		t.Fatal(err)
	}
	if rec := lastSleep(t, e, pane); rec == nil || rec.Reason != proto.SleepReasonOther {
		t.Fatalf("record = %+v, want other", rec)
	}
}

// Waking keeps the record and stamps when the chat woke.
func TestWake_KeepsLastSleepWithWokeAt(t *testing.T) {
	setWakeFlushTimeout(t, 200*time.Millisecond)
	e := newHibEnv(t)
	pane, _ := e.claudePane(t, CreatePaneOptions{})
	if err := e.mgr.HibernatePane(pane.ID); err != nil {
		t.Fatal(err)
	}
	if err := e.mgr.WakePane(pane.ID); err != nil {
		t.Fatal(err)
	}
	rec := lastSleep(t, e, pane)
	if rec == nil || rec.Reason != proto.SleepReasonOther || rec.WokeAt == nil {
		t.Fatalf("record after wake = %+v, want kept with woke_at", rec)
	}
}

func TestRestore_LegacyRowRecordsRestartLegacy(t *testing.T) {
	buf := captureLog(t)
	e := newHibEnv(t)
	e.mgr.hibernateAfter = testHibernateAfter
	sid := seedClaudeRow(t, e, "legacy", nil, time.Now().UTC())
	before := time.Now()
	if r := e.mgr.RestoreOrphans(0, 0); r.Dormant != 1 {
		t.Fatalf("restore = %+v", r)
	}
	rec := lastSleepOf(t, e, sid)
	if rec == nil || rec.Reason != proto.SleepReasonRestartLegacy {
		t.Fatalf("record = %+v, want restart_legacy", rec)
	}
	if rec.SleptAt.Before(before.Add(-time.Second)) {
		t.Fatalf("slept_at = %s, want the restore time", rec.SleptAt)
	}
	if lines := logLines(t, buf, "sleep: chat put to sleep"); len(lines) != 1 || lines[0]["reason"] != "restart_legacy" {
		t.Fatalf("log lines = %v", lines)
	}
}

func TestRestore_LowMemoryRecordsRestartLowMemory(t *testing.T) {
	e := newHibEnv(t)
	e.mgr.hibernateAfter = testHibernateAfter
	e.mgr.memInfo = func() (uint64, uint64, error) { return 1000 << 20, 200 << 20, nil }
	sid := seedClaudeRow(t, e, "awake", boolPtr(true), time.Now().UTC())
	if r := e.mgr.RestoreOrphans(0, 0); r.MemorySlept != 1 {
		t.Fatalf("restore = %+v", r)
	}
	rec := lastSleepOf(t, e, sid)
	if rec == nil || rec.Reason != proto.SleepReasonRestartLowMemory {
		t.Fatalf("record = %+v, want restart_low_memory", rec)
	}
	if rec.AvailableMB != 200 || rec.TotalMB != 1000 || rec.FloorPercent != restoreMemFloorPercent {
		t.Fatalf("numbers = %+v", rec)
	}
}

// A chat that was already asleep before the restart keeps the reason it
// went to sleep for.
func TestRestore_SleepingRowKeepsItsRecord(t *testing.T) {
	e := newHibEnv(t)
	e.mgr.hibernateAfter = testHibernateAfter
	sid := seedClaudeRow(t, e, "asleep", boolPtr(false), time.Now().UTC())
	slept := time.Now().Add(-time.Hour).UTC().Truncate(time.Second)
	if err := e.store.SetAsleep("p1", sid, proto.SleepRecord{SleptAt: slept, Reason: proto.SleepReasonMemoryBudget, BudgetMB: 512}); err != nil {
		t.Fatal(err)
	}
	if r := e.mgr.RestoreOrphans(0, 0); r.Dormant != 1 {
		t.Fatalf("restore = %+v", r)
	}
	rec := lastSleepOf(t, e, sid)
	if rec == nil || rec.Reason != proto.SleepReasonMemoryBudget || !rec.SleptAt.Equal(slept) {
		t.Fatalf("record = %+v, want the original memory_budget one", rec)
	}
}

// The pane list carries the record of a sleeping chat.
func TestProjectDetail_IncludesLastSleep(t *testing.T) {
	e := newHibEnv(t)
	pane, _ := e.claudePane(t, CreatePaneOptions{})
	if err := e.mgr.HibernatePane(pane.ID); err != nil {
		t.Fatal(err)
	}
	d, ok := e.mgr.ProjectDetail("p1")
	if !ok || len(d.Panes) != 1 {
		t.Fatalf("detail = %+v", d)
	}
	if d.Panes[0].LastSleep == nil || d.Panes[0].LastSleep.Reason != proto.SleepReasonOther {
		t.Fatalf("pane last_sleep = %+v", d.Panes[0].LastSleep)
	}
}

// Resuming a sleeping chat's session in a new pane also marks its record
// woken.
func TestResume_StampsWokeAt(t *testing.T) {
	e := newHibEnv(t)
	pane, _ := e.claudePane(t, CreatePaneOptions{})
	sid, _ := pane.CurrentSession()
	if err := e.mgr.HibernatePane(pane.ID); err != nil {
		t.Fatal(err)
	}
	if err := e.mgr.DeletePane("p1", pane.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := e.mgr.CreatePaneWith("p1", proto.PaneKindClaude, 80, 24, CreatePaneOptions{ResumeSessionID: sid}); err != nil {
		t.Fatal(err)
	}
	if rec := lastSleepOf(t, e, sid); rec == nil || rec.WokeAt == nil {
		t.Fatalf("record after resume = %+v, want woke_at set", rec)
	}
}
