package pty

import (
	"os"
	"reflect"
	"testing"
	"time"

	"github.com/rudie-verweij/reck-connect/proto"
)

// Tests never read the machine's real memory through the manager: a
// developer laptop that happens to be short of memory would otherwise
// put test panes to sleep at random. Tests that need pressure inject it.
func init() {
	readMemInfo = func() (MemInfo, error) { return plentyOfMemory, nil }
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
