package pty

import (
	"os"
	"reflect"
	"sync/atomic"
	"testing"
	"time"

	"github.com/rudie-verweij/reck-connect/daemon/internal/agent"
	"github.com/rudie-verweij/reck-connect/proto"
)

// Tests never read the machine's real memory through the manager: a
// developer laptop that happens to be short of memory would otherwise
// put test panes to sleep at random. Tests that need pressure inject it.
func init() {
	readMemInfo = func() (MemInfo, error) { return plentyOfMemory, nil }
	// The Linux defaults, whatever machine runs the tests.
	defaultFloorPct = 25
	emergencyFloorPct = 12
}

// age makes a pane look idle for d: started, typed into and transcript
// written d ago. Chats active within RecentActivityGrace are not picked.
func age(t *testing.T, e *hibEnv, p *Pane, d time.Duration) {
	t.Helper()
	then := time.Now().Add(-d)
	p.mu.Lock()
	p.startedAt = then
	if p.lastInputAt.After(then) {
		p.lastInputAt = then
	}
	p.mu.Unlock()
	if err := os.Chtimes(transcriptPathFor(t, e, p), then, then); err != nil {
		t.Fatal(err)
	}
}

var plentyOfMemory = MemInfo{Total: 16 << 30, Available: 12 << 30}

// lowMemory is far below any floor.
var lowMemory = MemInfo{Total: 16 << 30, Available: 256 << 20}

func withMemory(m *Manager, mem MemInfo) {
	m.memSleep.readMem = func() (MemInfo, error) { return mem, nil }
}

func withRSS(m *Manager, rss uint64) {
	m.memSleep.rssOf = func(*Pane, []byte) uint64 { return rss }
}

var t0 = time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC)

func cand(id string, idleMin int, rss uint64) SleepCandidate {
	return SleepCandidate{PaneID: id, LastActivity: t0.Add(-time.Duration(idleMin) * time.Minute), RSS: rss}
}

func TestPickToSleep_AboveFloorNone(t *testing.T) {
	mem := MemInfo{Total: 1000, Available: 500}
	chats := []SleepCandidate{cand("a", 600, 100), cand("b", 5, 100)}
	if got := PickToSleep(mem, chats, 25, 0, 0); len(got) != 0 {
		t.Fatalf("picked %v with half the memory free", got)
	}
}

func TestPickToSleep_BelowFloorOldestFirstUntilAbove(t *testing.T) {
	// Floor 25% of 1000 = 250; 200 available.
	mem := MemInfo{Total: 1000, Available: 200}
	chats := []SleepCandidate{
		cand("newest", 1, 100),
		cand("b", 30, 40),
		cand("a", 60, 30),
		{PaneID: "pinned", LastActivity: t0.Add(-10 * time.Hour), RSS: 500, Pinned: true},
	}
	// a frees 30 (230, still below), b frees 40 (270): stop there.
	want := []string{"a", "b"}
	if got := PickToSleep(mem, chats, 25, 0, 0); !reflect.DeepEqual(got, want) {
		t.Fatalf("picked %v, want %v", got, want)
	}
}

func TestPickToSleep_NothingSleepableReturnsEmpty(t *testing.T) {
	mem := MemInfo{Total: 1000, Available: 10}
	chats := []SleepCandidate{{PaneID: "busy", RSS: 300, Pinned: true}}
	if got := PickToSleep(mem, chats, 25, 0, 0); len(got) != 0 {
		t.Fatalf("picked %v, want nothing: every chat is pinned", got)
	}
}

func TestPickToSleep_OverBudget(t *testing.T) {
	// Plenty of free memory, but chats use 140 against a budget of 100.
	// The pinned chat counts toward the total but never sleeps.
	mem := MemInfo{Total: 1000, Available: 900}
	chats := []SleepCandidate{
		cand("b", 10, 60),
		cand("a", 20, 50),
		{PaneID: "busy", LastActivity: t0.Add(-time.Hour), RSS: 30, Pinned: true},
	}
	want := []string{"a"}
	if got := PickToSleep(mem, chats, 25, 100, 0); !reflect.DeepEqual(got, want) {
		t.Fatalf("picked %v, want %v", got, want)
	}
	// Budget 0 means no budget.
	if got := PickToSleep(mem, chats, 25, 0, 0); len(got) != 0 {
		t.Fatalf("picked %v with no budget set", got)
	}
}

func TestPickToSleep_NeedMakesRoom(t *testing.T) {
	// 300 available, floor 250: fine until a new chat needs 100.
	mem := MemInfo{Total: 1000, Available: 300}
	chats := []SleepCandidate{cand("b", 5, 60), cand("a", 50, 60)}
	if got := PickToSleep(mem, chats, 25, 0, 0); len(got) != 0 {
		t.Fatalf("picked %v without a need", got)
	}
	want := []string{"a"}
	if got := PickToSleep(mem, chats, 25, 0, 100); !reflect.DeepEqual(got, want) {
		t.Fatalf("picked %v, want %v", got, want)
	}
	// The need counts against the budget too.
	if got := PickToSleep(MemInfo{Total: 1000, Available: 900}, chats, 25, 200, 100); !reflect.DeepEqual(got, want) {
		t.Fatalf("budget with need: picked %v, want %v", got, want)
	}
	// A need larger than what is available must not wrap around.
	if got := PickToSleep(MemInfo{Total: 1000, Available: 50}, chats, 25, 0, 400); len(got) != 2 {
		t.Fatalf("picked %v, want both", got)
	}
}

func TestDescendantRSS(t *testing.T) {
	table := []byte("  1     0   100\n  2     1    50\n  3     2    25\n  4     0   999\n  5     1\n")
	got, err := descendantRSS(table, 1)
	if err != nil {
		t.Fatal(err)
	}
	if want := uint64(175) << 10; got != want {
		t.Fatalf("rss = %d, want %d", got, want)
	}
	if _, err := descendantRSS(table, 42); err == nil {
		t.Fatal("want an error for a pid that is not running")
	}
}

func TestChatRSS_Live(t *testing.T) {
	e := newHibEnv(t)
	a, _ := e.claudePane(t, CreatePaneOptions{})
	if got := e.mgr.chatRSS(a); got == 0 {
		t.Fatal("a running pane uses some memory")
	}
}

func setAgent(p *Pane, s proto.AgentState) {
	p.mu.Lock()
	p.agentState = s
	p.mu.Unlock()
}

// Far below the floor, the sweep still never touches a chat that is
// working, shows a prompt, keep-awake, or has child processes.
func TestSweep_NeverSleepsBusy(t *testing.T) {
	e := newHibEnv(t)
	e.mgr.hibernateAfter = testHibernateAfter
	working, _ := e.claudePane(t, CreatePaneOptions{})
	prompt, _ := e.claudePane(t, CreatePaneOptions{})
	awake, _ := e.claudePane(t, CreatePaneOptions{})
	idle, _ := e.claudePane(t, CreatePaneOptions{})
	withMemory(e.mgr, lowMemory)
	setAgent(working, proto.AgentStateWorking)
	setAgent(prompt, proto.AgentStateAttention)
	if err := e.mgr.SetPaneKeepAwake("p1", awake.ID, true); err != nil {
		t.Fatal(err)
	}
	if n := e.mgr.hibernateSweep(time.Now()); n != 1 {
		t.Fatalf("sweep hibernated %d panes, want 1 (only the idle one)", n)
	}
	if !idle.IsHibernated() {
		t.Error("the idle pane should sleep")
	}
	for name, p := range map[string]*Pane{"working": working, "prompt": prompt, "keep-awake": awake} {
		if p.State() != proto.PaneStateRunning {
			t.Errorf("%s pane was put to sleep", name)
		}
	}

	c := newHibEnvWith(t, "sleep 60 & ")
	c.mgr.hibernateAfter = testHibernateAfter
	withMemory(c.mgr, lowMemory)
	child, _ := c.claudePane(t, CreatePaneOptions{})
	if n := c.mgr.hibernateSweep(time.Now()); n != 0 {
		t.Fatalf("sweep hibernated %d panes, want 0", n)
	}
	if child.State() != proto.PaneStateRunning {
		t.Fatal("a pane with a child process must not sleep")
	}
}

// Idle time alone never puts a chat to sleep.
func TestSweep_NoTimeRule(t *testing.T) {
	e := newHibEnv(t)
	e.mgr.hibernateAfter = testHibernateAfter
	withMemory(e.mgr, plentyOfMemory)
	a, _ := e.claudePane(t, CreatePaneOptions{})
	old := time.Now().Add(-10 * time.Hour)
	if err := os.Chtimes(transcriptPathFor(t, e, a), old, old); err != nil {
		t.Fatal(err)
	}
	if n := e.mgr.hibernateSweep(time.Now().Add(10 * time.Hour)); n != 0 {
		t.Fatalf("sweep hibernated %d panes, want 0", n)
	}
	if a.State() != proto.PaneStateRunning {
		t.Fatal("a pane idle for 10 hours with room to spare must stay awake")
	}
}

// Below the floor, the chat idle longest goes first, and only as many
// as needed sleep.
func TestSweep_LongestIdleFirst(t *testing.T) {
	e := newHibEnv(t)
	e.mgr.hibernateAfter = testHibernateAfter
	a, _ := e.claudePane(t, CreatePaneOptions{})
	b, _ := e.claudePane(t, CreatePaneOptions{})
	c, _ := e.claudePane(t, CreatePaneOptions{})
	// Then memory runs short. Floor 25% of 10 GiB = 2.5 GiB; 2 GiB
	// free; each chat holds 1 GiB.
	withMemory(e.mgr, MemInfo{Total: 10 << 30, Available: 2 << 30})
	withRSS(e.mgr, 1<<30)
	age(t, e, a, time.Hour)
	// B was typed into after A started; C's transcript was written later still.
	b.mu.Lock()
	b.lastInputAt = time.Now().Add(time.Hour)
	b.mu.Unlock()
	later := time.Now().Add(2 * time.Hour)
	if err := os.Chtimes(transcriptPathFor(t, e, c), later, later); err != nil {
		t.Fatal(err)
	}
	if n := e.mgr.hibernateSweep(time.Now()); n != 1 {
		t.Fatalf("sweep hibernated %d panes, want 1", n)
	}
	if !a.IsHibernated() {
		t.Fatal("A, idle longest, should sleep")
	}
	if b.State() != proto.PaneStateRunning || c.State() != proto.PaneStateRunning {
		t.Fatal("B and C should stay awake")
	}
}

func TestSweep_OverBudget(t *testing.T) {
	e := newHibEnv(t)
	e.mgr.hibernateAfter = testHibernateAfter
	withMemory(e.mgr, plentyOfMemory)
	withRSS(e.mgr, 300<<20)
	a, _ := e.claudePane(t, CreatePaneOptions{})
	time.Sleep(20 * time.Millisecond)
	b, _ := e.claudePane(t, CreatePaneOptions{})
	age(t, e, a, time.Hour)
	age(t, e, b, 30*time.Minute)
	// The budget is set after both started: 600 MiB against 512.
	e.mgr.memSleep.budgetMB.Store(512)
	if n := e.mgr.hibernateSweep(time.Now()); n != 1 {
		t.Fatalf("sweep hibernated %d panes, want 1", n)
	}
	if !a.IsHibernated() || b.State() != proto.PaneStateRunning {
		t.Fatalf("a=%s b=%s; want the older one asleep", a.State(), b.State())
	}
}

// A new chat makes room for itself before it starts.
func TestMakeRoom_NewChatSleepsIdleOne(t *testing.T) {
	e := newHibEnv(t)
	e.mgr.hibernateAfter = testHibernateAfter
	// 2.8 GiB free of 10 GiB: above the 2.5 GiB floor, but not with
	// another 400 MiB chat on top.
	withMemory(e.mgr, MemInfo{Total: 10 << 30, Available: 2867 << 20})
	withRSS(e.mgr, 1<<30)
	a, _ := e.claudePane(t, CreatePaneOptions{})
	age(t, e, a, time.Hour)
	if n := e.mgr.hibernateSweep(time.Now()); n != 0 {
		t.Fatalf("sweep hibernated %d panes, want 0 while above the floor", n)
	}
	b, _ := e.claudePane(t, CreatePaneOptions{})
	if !a.IsHibernated() {
		t.Fatal("starting B should have put A to sleep first")
	}
	if b.State() != proto.PaneStateRunning {
		t.Fatal("B should be running")
	}
}

// Low memory with nothing that can sleep still lets the new chat start.
func TestMakeRoom_NothingToSleepStillStarts(t *testing.T) {
	e := newHibEnv(t)
	e.mgr.hibernateAfter = testHibernateAfter
	withMemory(e.mgr, lowMemory)
	a, _ := e.claudePane(t, CreatePaneOptions{})
	setAgent(a, proto.AgentStateWorking)
	b, _ := e.claudePane(t, CreatePaneOptions{})
	if a.State() != proto.PaneStateRunning || b.State() != proto.PaneStateRunning {
		t.Fatalf("a=%s b=%s; want both running", a.State(), b.State())
	}
}

func TestSweep_OffWhenSettingOff(t *testing.T) {
	e := newHibEnv(t)
	e.mgr.hibernateAfter = testHibernateAfter
	e.mgr.hibernateOff.Store(true)
	withMemory(e.mgr, lowMemory)
	a, _ := e.claudePane(t, CreatePaneOptions{})
	if n := e.mgr.hibernateSweep(time.Now()); n != 0 {
		t.Fatalf("sweep hibernated %d panes with the setting off", n)
	}
	e.mgr.MakeRoom(NewChatMemoryNeed)
	if a.State() != proto.PaneStateRunning {
		t.Fatal("nothing sleeps while hibernation is off")
	}
}

// Finding 1: a chat used in the last 10 minutes is not picked, unless
// available memory is below the emergency floor (12%).
func TestPick_RecentChatGraceUnlessEmergency(t *testing.T) {
	chats := []SleepCandidate{
		{PaneID: "recent", LastActivity: t0.Add(-2 * time.Minute), RSS: 100},
		{PaneID: "old", LastActivity: t0.Add(-30 * time.Minute), RSS: 10},
	}
	in := pickParams{chats: chats, floorPct: 25, now: t0, grace: RecentActivityGrace, emergencyPct: 12}
	in.mem = MemInfo{Total: 1000, Available: 200}
	if got := pick(in); !reflect.DeepEqual(got.ids, []string{"old"}) || got.enough {
		t.Fatalf("above the emergency floor: %+v, want only old, not enough", got)
	}
	in.mem = MemInfo{Total: 1000, Available: 100}
	if got := pick(in); !reflect.DeepEqual(got.ids, []string{"old", "recent"}) {
		t.Fatalf("below the emergency floor: %+v, want old then recent", got)
	}
}

// Finding 1: once below the floor, sleep until floor + 5 points; while
// reclaiming, keep going even above the floor; otherwise above the floor
// nothing happens.
func TestPick_HysteresisFloorPlusFive(t *testing.T) {
	chats := []SleepCandidate{cand("a", 90, 30), cand("b", 60, 30), cand("c", 30, 30)}
	in := pickParams{chats: chats, floorPct: 25, hysteresisPts: FloorHysteresisPoints, now: t0}
	in.mem = MemInfo{Total: 1000, Available: 240}
	if got := pick(in); !reflect.DeepEqual(got.ids, []string{"a", "b"}) {
		t.Fatalf("below floor: %v, want a and b (to 300)", got.ids)
	}
	in.mem = MemInfo{Total: 1000, Available: 260}
	if got := pick(in); len(got.ids) != 0 || got.triggered {
		t.Fatalf("above floor, not reclaiming: %+v, want nothing", got)
	}
	in.reclaiming = true
	if got := pick(in); !reflect.DeepEqual(got.ids, []string{"a", "b"}) {
		t.Fatalf("reclaiming between floor and floor+5: %v, want a and b", got.ids)
	}
}

// Finding 1 end to end: a chat that just finished a turn stays awake
// while memory is merely below the floor.
func TestSweep_JustUsedChatStaysAwake(t *testing.T) {
	e := newHibEnv(t)
	e.mgr.hibernateAfter = testHibernateAfter
	a, _ := e.claudePane(t, CreatePaneOptions{})
	withMemory(e.mgr, MemInfo{Total: 10 << 30, Available: 2 << 30}) // 20%: below floor, above 12%
	if n := e.mgr.hibernateSweep(time.Now()); n != 0 {
		t.Fatalf("slept %d; a chat used seconds ago must stay awake", n)
	}
	if a.State() != proto.PaneStateRunning {
		t.Fatal("pane should be running")
	}
}

// Finding 1: the sweep remembers it is reclaiming, and stops once
// memory reads at or above floor + 5.
func TestSweep_ReclaimsToFloorPlusFiveThenStops(t *testing.T) {
	e := newHibEnv(t)
	e.mgr.hibernateAfter = testHibernateAfter
	withRSS(e.mgr, 1<<20)
	a, _ := e.claudePane(t, CreatePaneOptions{})
	b, _ := e.claudePane(t, CreatePaneOptions{})
	age(t, e, a, 2*time.Hour)
	age(t, e, b, time.Hour)
	withMemory(e.mgr, MemInfo{Total: 100 << 30, Available: 24 << 30}) // below 25%
	if n := e.mgr.hibernateSweep(time.Now()); n != 2 {
		t.Fatalf("below floor: slept %d, want 2 (tiny chats never reach 30%%)", n)
	}
	c, _ := e.claudePane(t, CreatePaneOptions{})
	age(t, e, c, time.Hour)
	e.mgr.memSleep.mu.Lock()
	e.mgr.memSleep.backoffUntil = time.Time{}
	e.mgr.memSleep.mu.Unlock()
	withMemory(e.mgr, MemInfo{Total: 100 << 30, Available: 31 << 30}) // above floor+5: done
	if n := e.mgr.hibernateSweep(time.Now()); n != 0 {
		t.Fatalf("above floor+5: slept %d", n)
	}
	withMemory(e.mgr, MemInfo{Total: 100 << 30, Available: 27 << 30}) // between, not reclaiming
	if n := e.mgr.hibernateSweep(time.Now()); n != 0 || c.State() != proto.PaneStateRunning {
		t.Fatalf("between floor and floor+5 after recovering: slept %d", n)
	}
}

// Finding 1: when nothing can sleep, the sweep backs off instead of
// listing processes every 5 seconds, and scans again when memory drops.
func TestSweep_BacksOffWhenNothingCanSleep(t *testing.T) {
	e := newHibEnv(t)
	e.mgr.hibernateAfter = testHibernateAfter
	a, _ := e.claudePane(t, CreatePaneOptions{})
	setAgent(a, proto.AgentStateWorking)
	withMemory(e.mgr, MemInfo{Total: 100 << 30, Available: 11 << 30})
	scans := func() int {
		e.mgr.memSleep.mu.Lock()
		defer e.mgr.memSleep.mu.Unlock()
		return e.mgr.memSleep.scans
	}
	e.mgr.hibernateSweep(time.Now())
	e.mgr.hibernateSweep(time.Now())
	e.mgr.hibernateSweep(time.Now())
	if got := scans(); got != 1 {
		t.Fatalf("scans = %d, want 1 while backing off", got)
	}
	withMemory(e.mgr, MemInfo{Total: 100 << 30, Available: 5 << 30})
	e.mgr.hibernateSweep(time.Now())
	if got := scans(); got != 2 {
		t.Fatalf("scans = %d, want 2 after memory dropped further", got)
	}
}

// Finding 4: making room never delays a start by more than ~2 s, even
// when stopping a chat takes long, and a chat being stopped is not
// picked again.
func TestMakeRoom_BoundedWaitAndNoDoublePick(t *testing.T) {
	e := newHibEnv(t)
	e.mgr.hibernateAfter = testHibernateAfter
	a, _ := e.claudePane(t, CreatePaneOptions{})
	age(t, e, a, time.Hour)
	release := make(chan struct{})
	var calls atomic.Int32
	e.mgr.memSleep.stop = func(id string, _ time.Time) error {
		calls.Add(1)
		<-release
		return nil
	}
	defer close(release)
	withMemory(e.mgr, lowMemory)
	start := time.Now()
	e.mgr.MakeRoom(NewChatMemoryNeed)
	if d := time.Since(start); d > 3*time.Second {
		t.Fatalf("MakeRoom took %s", d)
	}
	// The lock is free and the pane is not picked a second time.
	done := make(chan int, 1)
	go func() { done <- e.mgr.hibernateSweep(time.Now()) }()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("sweep blocked behind a slow stop")
	}
	if got := calls.Load(); got != 1 {
		t.Fatalf("stop called %d times, want 1", got)
	}
}

// Codex chats can never sleep, so they are left out of the budget.
func TestSweep_CodexNotInBudget(t *testing.T) {
	e := newHibEnv(t)
	e.mgr.hibernateAfter = testHibernateAfter
	e.mgr.adapters = agent.NewRegistry(ValidateClaudeExtraArgs, []string{"/bin/sh", "-c", "exec cat"})
	a, _ := e.claudePane(t, CreatePaneOptions{})
	if _, err := e.mgr.CreatePaneWith("p1", proto.PaneKindCodex, 80, 24, CreatePaneOptions{}); err != nil {
		t.Fatal(err)
	}
	age(t, e, a, time.Hour)
	withRSS(e.mgr, 400<<20)
	e.mgr.memSleep.budgetMB.Store(512) // one chat fits; two would not
	if n := e.mgr.hibernateSweep(time.Now()); n != 0 {
		t.Fatalf("slept %d: the Codex chat must not count toward the budget", n)
	}
}
