package pty

import (
	"log/slog"
	"time"

	"github.com/rudie-verweij/reck-connect/daemon/internal/sessions"
	"github.com/rudie-verweij/reck-connect/proto"
)

// Why a chat went to sleep: every path that puts a Claude chat to sleep
// builds a proto.SleepRecord, stores it on the chat's session row (with
// the asleep flag, in one write) and logs one Info line. The memory rule
// also logs one line per pass that put chats to sleep. All lines start
// with "sleep:", so `journalctl --user -u reck-stationd | grep '"sleep:'`
// lists them.

const (
	logMsgChatSlept = "sleep: chat put to sleep"
	logMsgSweep     = "sleep: sweep"
)

func toMB(b uint64) uint64 { return b >> 20 }

// memorySleepRecord is the record for one chat the memory rule picked:
// the plan's machine-wide numbers plus the chat's own memory and idle time.
func memorySleepRecord(plan sleepPlan, paneID string, now time.Time) proto.SleepRecord {
	rec := proto.SleepRecord{
		SleptAt:       now.UTC(),
		Reason:        plan.reason,
		AvailableMB:   toMB(plan.mem.Available),
		TotalMB:       toMB(plan.mem.Total),
		FloorPercent:  plan.floorPct,
		BudgetMB:      toMB(plan.budget),
		ChatsMB:       toMB(plan.chatsRSS),
		PaneRSSMB:     toMB(plan.rss[paneID]),
		NeedMB:        toMB(plan.need),
		MakingRoom:    plan.makingRoom,
		Reclaiming:    plan.reclaiming,
		TargetPercent: plan.targetPct,
	}
	if rec.Reason == "" {
		rec.Reason = proto.SleepReasonOther
	}
	if at, ok := plan.measured[paneID]; ok && !at.IsZero() {
		rec.IdleSeconds = int64(now.Sub(at).Round(time.Second) / time.Second)
	}
	return rec
}

// restartSleepRecord is the record for a chat the boot restore brought
// back sleeping. total and avail are the restore's memory reading (zero
// when it was not needed or not readable).
func restartSleepRecord(reason proto.SleepReason, total, avail uint64, now time.Time) proto.SleepRecord {
	rec := proto.SleepRecord{SleptAt: now.UTC(), Reason: reason}
	if total > 0 {
		rec.TotalMB = toMB(total)
		rec.AvailableMB = toMB(avail)
		rec.FloorPercent = restoreMemFloorPercent
	}
	return rec
}

// manualSleepRecord is the record for a direct HibernatePane call.
func manualSleepRecord(now time.Time) proto.SleepRecord {
	return proto.SleepRecord{SleptAt: now.UTC(), Reason: proto.SleepReasonOther}
}

// markAsleep stores rec on the pane's session row and marks it asleep,
// then logs the sleep.
//
// It is skipped when the pane is no longer hibernated: a wake that started
// after the hibernation has written (or will write) awake, and its write
// must not be overwritten. Both writes hold pane.awakeMu.
func (m *Manager) markAsleep(pane *Pane, rec proto.SleepRecord) {
	pane.awakeMu.Lock()
	defer pane.awakeMu.Unlock()
	if !pane.IsHibernated() {
		return
	}
	sid, _ := pane.CurrentSession()
	logChatSlept(pane.ProjectID, pane.ID, sid, rec)
	if m.sessions == nil || sid == "" {
		return
	}
	if err := m.sessions.SetAsleep(pane.ProjectID, sid, rec); err != nil {
		slog.Warn("sessions: set asleep failed", "err", err, "project", pane.ProjectID, "session", shortSessionID(sid))
	}
}

// logChatSlept is the one line logged per chat put to sleep.
func logChatSlept(projectID, paneID, sessionID string, rec proto.SleepRecord) {
	slog.Info(logMsgChatSlept,
		"reason", string(rec.Reason),
		"project", projectID,
		"pane", paneID,
		"session", shortSessionID(sessionID),
		"available_mb", rec.AvailableMB,
		"total_mb", rec.TotalMB,
		"floor_percent", rec.FloorPercent,
		"budget_mb", rec.BudgetMB,
		"chats_mb", rec.ChatsMB,
		"pane_rss_mb", rec.PaneRSSMB,
		"need_mb", rec.NeedMB,
		"making_room", rec.MakingRoom,
		"reclaiming", rec.Reclaiming,
		"target_percent", rec.TargetPercent,
		"idle_for", (time.Duration(rec.IdleSeconds) * time.Second).String())
}

// logSleepSweep is the one line logged per pass of the memory rule that
// picked chats: why, how many were picked and how many actually slept.
func logSleepSweep(trigger string, plan sleepPlan, slept int) {
	slog.Info(logMsgSweep,
		"trigger", trigger,
		"reason", string(plan.reason),
		"picked", len(plan.ids),
		"slept", slept,
		"available_mb", toMB(plan.mem.Available),
		"total_mb", toMB(plan.mem.Total),
		"floor_percent", plan.floorPct,
		"budget_mb", toMB(plan.budget),
		"chats_mb", toMB(plan.chatsRSS),
		"need_mb", toMB(plan.need),
		"making_room", plan.makingRoom,
		"reclaiming", plan.reclaiming,
		"target_percent", plan.targetPct)
}

// restoreSleepRecord is why the boot restore brings a Claude row back
// sleeping: not enough memory, or a row from before the awake flag. nil
// for a row that was already asleep, which keeps its own record.
func restoreSleepRecord(e sessions.Entry, memorySlept bool, guard *restoreMemGuard, now time.Time) *proto.SleepRecord {
	var rec proto.SleepRecord
	switch {
	case memorySlept:
		rec = restartSleepRecord(proto.SleepReasonRestartLowMemory, guard.total, guard.avail, now)
	case e.Awake == nil:
		rec = restartSleepRecord(proto.SleepReasonRestartLegacy, 0, 0, now)
	default:
		return nil
	}
	return &rec
}
