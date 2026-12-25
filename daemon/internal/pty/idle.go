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
	// ChildCount is how many jobs run in the chat besides the agent and
	// Reck's own channel helper (see jobsInChat). -1 means it could not be
	// read.
	ChildCount int
	// LastActivity is the latest moment the pane was demonstrably in
	// use: transcript write, user input, or process start.
	LastActivity time.Time
}

// ShouldHibernate is the whole definition of "idle": whether a pane may
// be put to sleep when memory is needed. A pane qualifies only when
// every rule holds; anything uncertain keeps it alive, because a wrongly
// kept process costs memory while a wrongly stopped one costs the
// user's work.
//
// There is no time rule: how long a pane has been quiet only decides
// the order in which idle panes go to sleep (see PickToSleep).
func ShouldHibernate(sig IdleSignals) bool {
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
	// A job means background work (a shell, a dev server, a monitor).
	// Unknown is treated as "has jobs".
	if sig.ChildCount != 0 {
		return false
	}
	// No recorded activity means the pane's state is not known yet.
	return !sig.LastActivity.IsZero()
}
