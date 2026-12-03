package pty

import (
	"log/slog"
	"sort"
	"sync"
	"sync/atomic"
	"time"

	"github.com/rudie-verweij/reck-connect/proto"
)

// Smart hibernation: chats stay awake as long as the machine has room,
// and the chats idle longest go to sleep when it does not. Two limits,
// either of which triggers it:
//
//   - the floor: available memory must stay at or above a share of the
//     total (default 25%, well above earlyoom's 10%), so the daemon acts
//     before the OOM killer picks a victim on its own;
//   - the budget: optionally, all chats together may use at most this
//     much resident memory (0 = no budget).
//
// Only chats that ShouldHibernate allows are ever put to sleep: never
// one that is working, shows a prompt, has child processes, or has
// keep-awake on. When nothing can sleep, the daemon logs it and carries
// on; it never stops a working chat.

const (
	// DefaultFloorPercent is the default share of total memory kept free.
	DefaultFloorPercent = 25
	// NewChatMemoryNeed is the room made before a chat starts or wakes:
	// about what one Claude process uses.
	NewChatMemoryNeed uint64 = 400 << 20
	// memStuckLogEvery limits the "nothing can sleep" log line.
	memStuckLogEvery = time.Minute
)

// SleepCandidate is one running chat as the sleep rule sees it. Pinned
// chats (busy, keep-awake, not hibernatable) count toward the budget
// but are never picked.
type SleepCandidate struct {
	PaneID       string
	LastActivity time.Time
	RSS          uint64
	Pinned       bool
}

// PickToSleep returns the panes to put to sleep, longest idle first,
// until available memory minus need is at or above floorPct% of the
// total and the chats' total RSS plus need is within budget (budget 0 =
// no budget). It returns fewer, or none, when not enough chats can
// sleep.
func PickToSleep(mem MemInfo, chats []SleepCandidate, floorPct int, budget uint64, need uint64) []string {
	ids, _ := pickToSleep(mem, chats, floorPct, budget, need)
	return ids
}

// pickToSleep is PickToSleep that also reports whether the picks are
// expected to bring memory within limits.
func pickToSleep(mem MemInfo, chats []SleepCandidate, floorPct int, budget uint64, need uint64) ([]string, bool) {
	var floor uint64
	if floorPct > 0 {
		floor = mem.Total * uint64(floorPct) / 100
	}
	avail := mem.Available
	var used uint64
	for _, c := range chats {
		used += c.RSS
	}
	withinLimits := func() bool {
		if floorPct > 0 && avail < floor+need {
			return false
		}
		if budget > 0 && used+need > budget {
			return false
		}
		return true
	}
	sleepable := make([]SleepCandidate, 0, len(chats))
	for _, c := range chats {
		if !c.Pinned {
			sleepable = append(sleepable, c)
		}
	}
	sort.SliceStable(sleepable, func(i, j int) bool {
		if !sleepable[i].LastActivity.Equal(sleepable[j].LastActivity) {
			return sleepable[i].LastActivity.Before(sleepable[j].LastActivity)
		}
		return sleepable[i].PaneID < sleepable[j].PaneID
	})
	var ids []string
	for _, c := range sleepable {
		if withinLimits() {
			break
		}
		ids = append(ids, c.PaneID)
		// Estimate: the chat's memory comes back once it has stopped.
		// The next check reads the real figure.
		avail += c.RSS
		used -= c.RSS
	}
	return ids, withinLimits()
}

// memSleeper is the manager's smart-hibernation state.
type memSleeper struct {
	// mu serialises the periodic check and MakeRoom, so two of them
	// never pick the same chats from the same reading.
	mu        sync.Mutex
	lastStuck time.Time

	// floorPct and budgetMB are the user's limits. floorPct 0 means
	// DefaultFloorPercent; budgetMB 0 means no budget.
	floorPct atomic.Int64
	budgetMB atomic.Int64

	// Test hooks. nil = the real readers.
	readMem func() (MemInfo, error)
	rssOf   func(p *Pane, table []byte) uint64
}

func (m *Manager) memFloorPercent() int {
	if v := m.memSleep.floorPct.Load(); v > 0 {
		return int(v)
	}
	return DefaultFloorPercent
}

func (m *Manager) memBudget() uint64 {
	if v := m.memSleep.budgetMB.Load(); v > 0 {
		return uint64(v) << 20
	}
	return 0
}

func (m *Manager) readMemory() (MemInfo, error) {
	if m.memSleep.readMem != nil {
		return m.memSleep.readMem()
	}
	return readMemInfo()
}

// paneRSS is the resident memory of the pane's process tree, from a
// processTable listing. 0 when it cannot be read.
func (m *Manager) paneRSS(p *Pane, table []byte) uint64 {
	if m.memSleep.rssOf != nil {
		return m.memSleep.rssOf(p, table)
	}
	pid, ok := p.Pid()
	if !ok || table == nil {
		return 0
	}
	n, err := descendantRSS(table, pid)
	if err != nil {
		return 0
	}
	return n
}

// chatRSS is the resident memory of the pane's whole process tree.
func (m *Manager) chatRSS(p *Pane) uint64 {
	table, err := processTable()
	if err != nil {
		return 0
	}
	return m.paneRSS(p, table)
}

// MakeRoom puts idle chats to sleep, longest idle first, until a new
// chat needing `need` bytes fits under the floor and the budget. Called
// before a chat starts or wakes. It never blocks the start: when nothing
// can sleep it logs and returns.
func (m *Manager) MakeRoom(need uint64) {
	if m.hibernateWindow() <= 0 {
		return
	}
	m.sleepForMemory(need, "making room for a chat")
}

// sleepForMemory is one check of the memory rule. It returns how many
// chats it put to sleep.
func (m *Manager) sleepForMemory(need uint64, why string) int {
	m.memSleep.mu.Lock()
	defer m.memSleep.mu.Unlock()

	mem, err := m.readMemory()
	if err != nil {
		m.logMemStuck("hibernation: cannot read memory", "err", err)
		return 0
	}
	floorPct, budget := m.memFloorPercent(), m.memBudget()
	// The common case costs one memory read: above the floor with no
	// budget, there is nothing to measure per chat.
	if budget == 0 && mem.Available >= mem.Total*uint64(floorPct)/100+need {
		return 0
	}

	table, tableErr := processTable()
	if tableErr != nil {
		table = nil
	}
	var chats []SleepCandidate
	measured := make(map[string]time.Time)
	for _, pane := range m.AllPanes() {
		if pane.Kind != proto.PaneKindClaude && pane.Kind != proto.PaneKindCodex {
			continue
		}
		pid, running := pane.Pid()
		if !running {
			continue
		}
		activity := m.lastActivity(pane)
		sig := IdleSignals{
			Kind:         pane.Kind,
			State:        pane.State(),
			AgentState:   pane.AgentState(),
			KeepAwake:    m.PaneKeepAwake(pane),
			LastActivity: activity,
			ChildCount:   -1,
		}
		if table != nil {
			if n, err := countDescendants(table, pid); err == nil {
				sig.ChildCount = n
			}
		}
		measured[pane.ID] = activity
		chats = append(chats, SleepCandidate{
			PaneID:       pane.ID,
			LastActivity: activity,
			RSS:          m.paneRSS(pane, table),
			Pinned:       !ShouldHibernate(sig),
		})
	}

	ids, enough := pickToSleep(mem, chats, floorPct, budget, need)
	slept := 0
	for _, id := range ids {
		if err := m.hibernatePaneIfQuietSince(id, measured[id]); err != nil {
			slog.Warn("hibernate pane failed", "pane", id, "err", err)
			enough = false
			continue
		}
		slog.Info("hibernate pane",
			"pane", id,
			"reason", why,
			"available_mb", mem.Available>>20,
			"total_mb", mem.Total>>20,
			"floor_percent", floorPct,
			"budget_mb", budget>>20,
			"idle_for", time.Since(measured[id]).Round(time.Second).String())
		slept++
	}
	if !enough {
		m.logMemStuck("hibernation: memory is low and no idle chat can sleep",
			"available_mb", mem.Available>>20,
			"total_mb", mem.Total>>20,
			"floor_percent", floorPct,
			"budget_mb", budget>>20,
			"need_mb", need>>20)
	}
	return slept
}

// logMemStuck logs at most once per memStuckLogEvery. The caller holds
// memSleep.mu.
func (m *Manager) logMemStuck(msg string, args ...any) {
	now := time.Now()
	if now.Sub(m.memSleep.lastStuck) < memStuckLogEvery {
		return
	}
	m.memSleep.lastStuck = now
	slog.Warn(msg, args...)
}
