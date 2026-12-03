package pty

import (
	"time"

	"github.com/rudie-verweij/reck-connect/proto"
)

// IdleSignals is everything the hibernation policy looks at for one pane.
type IdleSignals struct {
	Kind       proto.PaneKind
	State      proto.PaneState
	AgentState proto.AgentState
	// KeepAwake is the user's per-pane opt-out.
	KeepAwake bool
	// ChildCount is how many processes hang off the pane's agent
	// process. -1 means it could not be read.
	ChildCount int
	// LastActivity is the latest moment the pane was demonstrably in
	// use: transcript write, user input, or process start.
	LastActivity time.Time
}

// ShouldHibernate is the whole definition of "idle". A pane is stopped
// only when every rule holds; anything uncertain keeps it alive, because
// a wrongly kept process costs memory while a wrongly stopped one costs
// the user's work.
//
// after is the quiet period (75 minutes in production). It is longer
// than the prompt-cache lifetime the panes use, so a pane that qualifies
// has no warm cache left to lose. after <= 0 disables hibernation.
func ShouldHibernate(sig IdleSignals, now time.Time, after time.Duration) bool {
	if after <= 0 {
		return false
	}
	if sig.Kind != proto.PaneKindClaude {
		return false
	}
	if sig.State != proto.PaneStateRunning {
		return false
	}
	if sig.KeepAwake {
		return false
	}
	// idle = the turn finished; unknown = no hook event since start, or
	// the user interrupted with Esc. Both mean Claude is waiting at the
	// prompt. working and attention (a permission prompt) never sleep.
	if sig.AgentState != proto.AgentStateIdle && sig.AgentState != proto.AgentStateUnknown {
		return false
	}
	// A child means background work (a shell, a dev server, a monitor).
	// Unknown is treated as "has children".
	if sig.ChildCount != 0 {
		return false
	}
	if sig.LastActivity.IsZero() {
		return false
	}
	return now.Sub(sig.LastActivity) >= after
}
