package pty

import (
	"log/slog"
	"runtime"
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
//     total (default 25% on Linux, well above earlyoom's 10%; 10% on
//     macOS, see platformFloorPercent), so the daemon acts before the
//     OOM killer picks a victim on its own. Once below it, chats sleep
//     until available memory is back at floor + FloorHysteresisPoints,
//     so the daemon does not stop one chat every few seconds;
//   - the budget: optionally, all Claude chats together may use at most
//     this much resident memory (0 = no budget). Codex chats never sleep
//     and are left out of the total.
//
// Only chats that ShouldHibernate allows are ever put to sleep: never
// one that is working, shows a prompt, has child processes, or has
// keep-awake on. A chat used within RecentActivityGrace is also left
// alone unless available memory is below the emergency floor. When
// nothing can sleep, the daemon logs it, backs off, and carries on; it
// never stops a working chat.

const (
	// NewChatMemoryNeed is the room made before a chat starts or wakes:
	// about what one Claude process uses.
	NewChatMemoryNeed uint64 = 400 << 20
	// RecentActivityGrace keeps a chat that was just used awake, so a
	// chat is not stopped seconds after its turn ends (and then woken,
	// stopping another) while memory stays low because of other programs.
	RecentActivityGrace = 10 * time.Minute
	// FloorHysteresisPoints: once below the floor, sleep until available
	// memory is this many percentage points above it.
	FloorHysteresisPoints = 5
	// memStuckLogEvery limits the "nothing can sleep" log line.
	memStuckLogEvery = time.Minute
	// memBackoff is how long the periodic check skips the process scan
	// after finding nothing that can sleep, unless memory drops further.
	memBackoff = time.Minute
	// makeRoomMaxWait bounds how long a chat start or wake waits for the
	// chats being stopped to make room; the stopping goes on afterwards.
	makeRoomMaxWait = 2 * time.Second
)

// Platform defaults; variables so tests can pin them.
var (
	defaultFloorPct   = platformFloorPercent(runtime.GOOS)
	emergencyFloorPct = platformEmergencyPercent(runtime.GOOS)
)

// platformFloorPercent is the default free-memory floor. Linux stations
// run earlyoom, which kills at 10% available, so the floor sits well
// above it. macOS has no OOM killer in that sense: it compresses and
// swaps, and its kern.memorystatus_level on a normal Mac with a browser
// open is typically 20 to 50%. 10% there means real pressure without
// firing in everyday use.
func platformFloorPercent(goos string) int {
	if goos == "darwin" {
		return 10
	}
	return 25
}

// platformEmergencyPercent is the level below which even a chat used in
// the last RecentActivityGrace may be put to sleep: just above earlyoom's
// 10% on Linux, and half the default floor on macOS.
func platformEmergencyPercent(goos string) int {
	if goos == "darwin" {
		return 5
	}
	return 12
}

// DefaultFloorPercent is the default share of total memory kept free on
// this machine.
func DefaultFloorPercent() int { return defaultFloorPct }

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
// sleep. It applies no grace period and no hysteresis; the manager's
// check adds both (see pick).
func PickToSleep(mem MemInfo, chats []SleepCandidate, floorPct int, budget uint64, need uint64) []string {
	return pick(pickParams{mem: mem, chats: chats, floorPct: floorPct, budget: budget, need: need}).ids
}

type pickParams struct {
	mem      MemInfo
	chats    []SleepCandidate
	floorPct int
	budget   uint64
	need     uint64
	// hysteresisPts: once the floor is crossed (or while reclaiming),
	// sleep until floorPct + hysteresisPts.
	hysteresisPts int
	reclaiming    bool
	// grace: chats active within it are skipped unless available memory
	// is below emergencyPct of the total.
	now          time.Time
	grace        time.Duration
	emergencyPct int
}

type pickResult struct {
	ids []string
	// triggered: a limit was crossed (or reclaiming continued).
	triggered bool
	// floorLow: available memory was below the floor itself.
	floorLow bool
	// enough: the picks are expected to bring memory within limits.
	enough bool
	// reason: memory_floor when free memory is (or, while reclaiming,
	// still is) under the floor goal, else memory_budget. Empty when no
	// limit was crossed.
	reason proto.SleepReason
	// makingRoom: the limit is crossed only once need is added (a chat
	// is starting or waking). reclaiming: free memory is above the floor
	// but still below the floor + hysteresis goal from an earlier
	// crossing. targetPct: the free-memory goal (floor reason only).
	makingRoom bool
	reclaiming bool
	targetPct  int
}

func pick(p pickParams) pickResult {
	pct := func(n int) uint64 {
		if n <= 0 {
			return 0
		}
		return p.mem.Total * uint64(n) / 100
	}
	avail := p.mem.Available
	var used uint64
	for _, c := range p.chats {
		used += c.RSS
	}
	used0 := used
	floor := pct(p.floorPct)
	floorLow := p.floorPct > 0 && avail < floor+p.need
	overBudget := p.budget > 0 && used+p.need > p.budget
	goal := floor
	if p.floorPct > 0 && (floorLow || p.reclaiming) {
		goal = pct(p.floorPct + p.hysteresisPts)
	}
	reclaimLow := p.reclaiming && p.floorPct > 0 && avail < goal+p.need
	if !floorLow && !overBudget && !reclaimLow {
		return pickResult{enough: true}
	}
	withinLimits := func() bool {
		if p.floorPct > 0 && avail < goal+p.need {
			return false
		}
		return p.budget == 0 || used+p.need <= p.budget
	}
	emergencyPct := p.emergencyPct
	if emergencyPct > p.floorPct {
		emergencyPct = p.floorPct
	}
	emergency := pct(emergencyPct)

	sleepable := make([]SleepCandidate, 0, len(p.chats))
	for _, c := range p.chats {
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
		recent := p.grace > 0 && p.now.Sub(c.LastActivity) < p.grace
		if recent && !(emergencyPct > 0 && avail < emergency+p.need) {
			continue
		}
		ids = append(ids, c.PaneID)
		// Estimate: the chat's memory comes back once it has stopped.
		// The next check reads the real figure.
		avail += c.RSS
		used -= c.RSS
	}
	res := pickResult{ids: ids, triggered: true, floorLow: floorLow, enough: withinLimits()}
	switch {
	case floorLow || reclaimLow:
		res.reason = proto.SleepReasonMemoryFloor
		res.targetPct = p.floorPct
		if floorLow || p.reclaiming {
			res.targetPct = p.floorPct + p.hysteresisPts
		}
		belowFloor := p.mem.Available < floor
		res.reclaiming = !belowFloor && p.reclaiming && p.mem.Available < goal
		res.makingRoom = !belowFloor && !res.reclaiming
	default:
		res.reason = proto.SleepReasonMemoryBudget
		res.makingRoom = used0 <= p.budget
	}
	return res
}

// memSleeper is the manager's smart-hibernation state.
type memSleeper struct {
	// mu guards the fields below. It is held while choosing chats, never
	// while stopping them.
	mu         sync.Mutex
	lastStuck  time.Time
	reclaiming bool
	// stopping holds panes picked and not yet stopped, so a concurrent
	// check does not pick them again.
	stopping map[string]bool
	// backoffUntil/backoffAvail: after finding nothing that can sleep,
	// the periodic check skips the scan until then, unless available
	// memory has dropped further.
	backoffUntil time.Time
	backoffAvail uint64
	// scans counts process scans (for tests).
	scans int

	// floorPct and budgetMB are the user's limits. floorPct 0 means the
	// platform default; budgetMB 0 means no budget.
	floorPct atomic.Int64
	budgetMB atomic.Int64

	// Test hooks. nil = the real ones.
	readMem func() (MemInfo, error)
	rssOf   func(p *Pane, table []byte) uint64
	stop    func(paneID string, measured time.Time) error
}

func (m *Manager) memFloorPercent() int {
	if v := m.memSleep.floorPct.Load(); v > 0 {
		return int(v)
	}
	return defaultFloorPct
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

// paneRSS is the memory of the pane's chat: its systemd scope's working
// set for a holder pane in a scope, else the resident memory of its
// process tree from a processTable listing. 0 when it cannot be read.
func (m *Manager) paneRSS(p *Pane, table []byte) uint64 {
	if m.memSleep.rssOf != nil {
		return m.memSleep.rssOf(p, table)
	}
	pid, ok := p.Pid()
	if !ok {
		return 0
	}
	// A holder pane in its own scope: the kernel's count for the scope
	// (memory_scope.go), which includes jobs that left the process tree.
	if n, ok := scopeMemory(pid, p.ID); ok {
		return n
	}
	if table == nil {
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

func (m *Manager) stopForMemory(paneID string, measured time.Time, rec proto.SleepRecord) error {
	if m.memSleep.stop != nil {
		return m.memSleep.stop(paneID, measured)
	}
	return m.hibernatePaneIfQuietSince(paneID, measured, rec)
}

// MakeRoom puts idle chats to sleep, longest idle first, until a new
// chat needing `need` bytes fits under the floor and the budget. Called
// before a chat starts or wakes. It waits at most makeRoomMaxWait for
// the chats to stop; when nothing can sleep it logs and returns.
func (m *Manager) MakeRoom(need uint64) {
	if m.hibernateWindow() <= 0 {
		return
	}
	plan := m.planSleep(need)
	if len(plan.ids) == 0 {
		return
	}
	done := make(chan struct{})
	go func() {
		m.runSleepPlan(plan, "making room for a chat")
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(makeRoomMaxWait):
		slog.Info("hibernation: starting the chat while others are still stopping", "stopping", len(plan.ids))
	}
}

// sleepForMemory is one periodic check of the memory rule. It returns
// how many chats it put to sleep.
func (m *Manager) sleepForMemory(need uint64, why string) int {
	return m.runSleepPlan(m.planSleep(need), why)
}

type sleepPlan struct {
	ids      []string
	measured map[string]time.Time
	mem      MemInfo
	floorPct int
	budget   uint64
	need     uint64
	reason   proto.SleepReason
	// rss is each measured chat's memory; chatsRSS their total.
	rss      map[string]uint64
	chatsRSS uint64
	// See pickResult.
	makingRoom, reclaiming bool
	targetPct              int
}

// planSleep reads memory and, when a limit is crossed, picks the chats
// to stop and marks them as stopping. It holds memSleep.mu only while
// choosing.
func (m *Manager) planSleep(need uint64) sleepPlan {
	mem, err := m.readMemory()
	ms := &m.memSleep
	ms.mu.Lock()
	defer ms.mu.Unlock()
	if err != nil {
		m.logMemStuck("hibernation: cannot read memory", "err", err)
		return sleepPlan{}
	}
	now := time.Now()
	floorPct, budget := m.memFloorPercent(), m.memBudget()
	pct := func(n int) uint64 { return mem.Total * uint64(n) / 100 }
	if mem.Available >= pct(floorPct+FloorHysteresisPoints) {
		ms.reclaiming = false
	}
	goal := pct(floorPct)
	if ms.reclaiming {
		goal = pct(floorPct + FloorHysteresisPoints)
	}
	// The common case costs one memory read: above the floor with no
	// budget, there is nothing to measure per chat.
	if budget == 0 && mem.Available >= goal+need {
		return sleepPlan{}
	}
	// Nothing could sleep a moment ago: do not rescan every 5 seconds
	// unless memory dropped further. Starting or waking a chat (need > 0)
	// always looks.
	if need == 0 && now.Before(ms.backoffUntil) && mem.Available+mem.Total/50 >= ms.backoffAvail {
		return sleepPlan{}
	}

	table, tableErr := processTable()
	if tableErr != nil {
		table = nil
	}
	ms.scans++
	var chats []SleepCandidate
	measured := make(map[string]time.Time)
	rss := make(map[string]uint64)
	var chatsRSS uint64
	for _, pane := range m.AllPanes() {
		// Codex chats never sleep, so they are left out of the budget.
		if pane.Kind != proto.PaneKindClaude || ms.stopping[pane.ID] {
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
		paneRSS := m.paneRSS(pane, table)
		rss[pane.ID] = paneRSS
		chatsRSS += paneRSS
		chats = append(chats, SleepCandidate{
			PaneID:       pane.ID,
			LastActivity: activity,
			RSS:          paneRSS,
			Pinned:       !ShouldHibernate(sig),
		})
	}

	res := pick(pickParams{
		mem: mem, chats: chats, floorPct: floorPct, budget: budget, need: need,
		hysteresisPts: FloorHysteresisPoints, reclaiming: ms.reclaiming,
		now: now, grace: RecentActivityGrace, emergencyPct: emergencyFloorPct,
	})
	// Reclaiming starts when memory itself is below the floor, not when
	// only a new chat's need would take it there.
	if mem.Available < pct(floorPct) {
		ms.reclaiming = true
	}
	if res.enough {
		ms.backoffUntil = time.Time{}
	} else {
		if len(res.ids) == 0 && need == 0 {
			ms.backoffUntil = now.Add(memBackoff)
			ms.backoffAvail = mem.Available
		}
		m.logMemStuck("hibernation: memory is low and no idle chat can sleep",
			"available_mb", mem.Available>>20,
			"total_mb", mem.Total>>20,
			"floor_percent", floorPct,
			"budget_mb", budget>>20,
			"need_mb", need>>20)
	}
	if ms.stopping == nil {
		ms.stopping = make(map[string]bool)
	}
	for _, id := range res.ids {
		ms.stopping[id] = true
	}
	return sleepPlan{
		ids: res.ids, measured: measured, mem: mem, floorPct: floorPct, budget: budget,
		need: need, reason: res.reason, rss: rss, chatsRSS: chatsRSS,
		makingRoom: res.makingRoom, reclaiming: res.reclaiming, targetPct: res.targetPct,
	}
}

// runSleepPlan stops the planned chats, without holding memSleep.mu,
// and returns how many it stopped.
func (m *Manager) runSleepPlan(plan sleepPlan, why string) int {
	slept := 0
	for _, id := range plan.ids {
		err := m.stopForMemory(id, plan.measured[id], memorySleepRecord(plan, id, time.Now()))
		m.memSleep.mu.Lock()
		delete(m.memSleep.stopping, id)
		m.memSleep.mu.Unlock()
		if err != nil {
			slog.Warn("hibernate pane failed", "pane", id, "err", err)
			continue
		}
		slept++
	}
	if len(plan.ids) > 0 {
		logSleepSweep(why, plan, slept)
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
