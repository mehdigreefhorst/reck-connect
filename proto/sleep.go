package proto

import "time"

// SleepReason says why the daemon put a Claude chat to sleep (stopped its
// process and kept the pane). Mirrored by SleepReason in proto.ts.
type SleepReason string

const (
	// SleepReasonMemoryFloor: free memory was below the floor (or the
	// daemon was still reclaiming up to floor + 5 points after crossing it).
	SleepReasonMemoryFloor SleepReason = "memory_floor"
	// SleepReasonMemoryBudget: the Claude chats together used more than the
	// memory budget, with free memory above the floor.
	SleepReasonMemoryBudget SleepReason = "memory_budget"
	// SleepReasonRestartLegacy: the daemon restarted and the chat's row was
	// written before the awake flag existed, so it came back sleeping.
	SleepReasonRestartLegacy SleepReason = "restart_legacy"
	// SleepReasonRestartLowMemory: the daemon restarted and the chat was
	// awake, but there was not enough memory to start every awake chat.
	SleepReasonRestartLowMemory SleepReason = "restart_low_memory"
	// SleepReasonUser: the user asked for it. Reserved: no control sends
	// a chat to sleep on request yet.
	SleepReasonUser SleepReason = "user"
	// SleepReasonHolderUpgrade: the chat was idle on an older pane-holder
	// build and was put to sleep to be woken on the current one at once.
	SleepReasonHolderUpgrade SleepReason = "holder_upgrade"
	// SleepReasonOther: anything else (e.g. a direct HibernatePane call).
	SleepReasonOther SleepReason = "other"
)

// SleepRecord is the last time a chat was put to sleep and why, with the
// numbers the daemon decided on. It is persisted with the chat's session
// row and kept after the chat wakes (WokeAt is then set), so the reason
// stays readable; the next sleep replaces it. Memory figures are MiB;
// zero means not known or not relevant to the reason.
type SleepRecord struct {
	SleptAt time.Time   `json:"slept_at"`
	Reason  SleepReason `json:"reason"`
	// AvailableMB and TotalMB: the machine's available and total memory
	// at the decision.
	AvailableMB uint64 `json:"available_mb,omitempty"`
	TotalMB     uint64 `json:"total_mb,omitempty"`
	// FloorPercent: the share of total memory kept free.
	FloorPercent int `json:"floor_percent,omitempty"`
	// BudgetMB: the limit on all Claude chats' memory (0 = no budget).
	BudgetMB uint64 `json:"budget_mb,omitempty"`
	// ChatsMB: all running Claude chats' memory together at the decision.
	ChatsMB uint64 `json:"chats_mb,omitempty"`
	// PaneRSSMB: this chat's own memory, when it could be read.
	PaneRSSMB uint64 `json:"pane_rss_mb,omitempty"`
	// NeedMB: room being made for a chat that was starting or waking.
	NeedMB uint64 `json:"need_mb,omitempty"`
	// MakingRoom: a limit was crossed only once the memory of a chat that
	// was starting or waking (NeedMB) was counted; without it the machine
	// was within its limits.
	MakingRoom bool `json:"making_room,omitempty"`
	// Reclaiming: free memory was above the floor but still below
	// TargetPercent, the floor + 5 points the daemon frees up to after a
	// crossing.
	Reclaiming bool `json:"reclaiming,omitempty"`
	// TargetPercent: the free-memory share the daemon was freeing up to
	// (memory_floor only).
	TargetPercent int `json:"target_percent,omitempty"`
	// IdleSeconds: how long the chat had been idle.
	IdleSeconds int64 `json:"idle_seconds,omitempty"`
	// WokeAt is set once the chat has been woken after this sleep.
	WokeAt *time.Time `json:"woke_at,omitempty"`
}

// Woken returns a copy of r marked as woken at t. Nil stays nil; a record
// already marked keeps its first wake time.
func (r *SleepRecord) Woken(t time.Time) *SleepRecord {
	if r == nil {
		return nil
	}
	c := *r
	if c.WokeAt == nil {
		w := t
		c.WokeAt = &w
	}
	return &c
}

// Clone returns a deep copy of r (nil stays nil).
func (r *SleepRecord) Clone() *SleepRecord {
	if r == nil {
		return nil
	}
	c := *r
	if r.WokeAt != nil {
		w := *r.WokeAt
		c.WokeAt = &w
	}
	return &c
}
