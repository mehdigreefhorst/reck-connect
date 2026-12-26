package summaries

import (
	"context"
	"sort"
	"time"

	"github.com/rudie-verweij/reck-connect/daemon/internal/pty"
)

// The hand-back (#280, Mehdi's decision of 6 Dec): in a chat an
// orchestrator worked in, a turn no submit started (a notice's, a task
// notification's) is handed back to it once the chat is quiet, so it learns what
// happened without it.
const (
	// HandedBack is a hand-back's report outcome.
	HandedBack = "handed back"
	// handBackTyping: a keystroke of unsent input this recent holds a check.
	handBackTyping = 60 * time.Second
	// handBackWindow: only within this long of the orchestrator's last turn.
	handBackWindow = 12 * time.Hour
)

// handBackChecks are the checks after the chat's latest such turn. Each
// sends only when there is a reply newer than the last report or
// hand-back; the first normally has one, the turn that anchored it.
var handBackChecks = []time.Duration{2 * time.Minute, 5 * time.Minute, 15 * time.Minute}

type handBack struct {
	orch   pty.Sender
	anchor time.Time
	turn   time.Time // start of the turn that anchored it
	next   int       // index into handBackChecks
}

// anchorHandBackLocked notes a turn's end for the hand-back: an
// orchestrator's or the user's own turn cancels it (the user's own turns
// report to nobody, #363); a turn no submit started (a notice's)
// (re)anchors it. Caller holds s.mu.
func (s *Scheduler) anchorHandBackLocked(v PaneView) {
	k := v.key()
	if v.Origin != pty.OriginNone || v.LastSubmitByUser || v.LastOrchestrator == (pty.Sender{}) {
		delete(s.handBacks, k)
		return
	}
	at := v.EndedAt
	if at.IsZero() {
		at = s.now()
	}
	if at.Sub(v.LastOrchAt) > handBackWindow {
		delete(s.handBacks, k)
		return
	}
	s.handBacks[k] = handBack{orch: v.LastOrchestrator, anchor: at, turn: v.OriginAt}
}

// coverLocked records that what the chat wrote up to t has reached its
// orchestrator (a report or a hand-back). Caller holds s.mu.
func (s *Scheduler) coverLocked(k string, t time.Time) {
	if t.After(s.covered[k]) {
		s.covered[k] = t
	}
}

func (s *Scheduler) tickHandBacks(ctx context.Context, now time.Time, cfg Settings, byKey map[string]PaneView) {
	s.mu.Lock()
	keys := make([]string, 0, len(s.handBacks))
	for k := range s.handBacks {
		keys = append(keys, k)
	}
	s.mu.Unlock()
	sort.Strings(keys)
	for _, k := range keys {
		s.mu.Lock()
		hb, ok := s.handBacks[k]
		v, open := byKey[k]
		_, owed := s.pending[k] // the owed report goes first
		switch {
		case !ok:
			s.mu.Unlock()
			continue
		case !open || v.Asleep || v.LastSubmitByUser || v.LastOrchAt.After(hb.anchor) || now.Sub(v.LastOrchAt) > handBackWindow:
			// Closed, asleep, the user has prompted since (their own work,
			// #363), the orchestrator is back, or its last turn here is
			// too long ago.
			delete(s.handBacks, k)
			s.mu.Unlock()
			continue
		case now.Before(hb.anchor.Add(handBackChecks[hb.next])),
			!v.TypingAt.IsZero() && now.Sub(v.TypingAt) < handBackTyping,
			v.Activity.Working, s.running[k], owed:
			s.mu.Unlock()
			continue
		}
		for hb.next < len(handBackChecks) && !now.Before(hb.anchor.Add(handBackChecks[hb.next])) {
			hb.next++
		}
		if hb.next == len(handBackChecks) {
			delete(s.handBacks, k)
		} else {
			s.handBacks[k] = hb
		}
		covered := s.covered[k]
		if s.toldLocked(k, hb.orch, hb.turn, covered) {
			// The chat told its orchestrator itself since the last report
			// (#341): nothing to hand back.
			s.coverLocked(k, now)
			s.standForLocked(k, now)
			s.mu.Unlock()
			continue
		}
		s.mu.Unlock()

		if !LastReplyAt(v.TranscriptPath).After(covered) {
			continue // nothing new since the last report or hand-back
		}
		v.Orchestrator = hb.orch
		real := cfg.Enabled && s.workSince(v, s.since(v)).RealBy(cfg)
		s.mu.Lock()
		s.coverLocked(k, now)
		if real && !s.running[k] && s.runningCountLocked() < cfg.MaxForks {
			s.startLocked(ctx, v, "report", HandedBack)
			s.mu.Unlock()
			continue
		}
		s.mu.Unlock()
		s.report(v, HandedBack, LastReplyExcerpt(v.TranscriptPath, excerptRunes), "reply")
	}
}
