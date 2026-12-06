package orchestrator

import (
	"github.com/rudie-verweij/reck-connect/daemon/internal/pty"
	"github.com/rudie-verweij/reck-connect/proto"
)

// HolderUpgradeBusy is the daemon's holder-upgrade guard (phase 10 of
// docs/plans/chats-survive-daemon-restart.md): a non-empty reason keeps an
// orchestrator's chat on its holder build for now. An orchestrator has
// work in flight while reports wait to be typed into it, or while a chat
// on this daemon runs a turn it started. Its own turn (working, a prompt)
// is the pane's agent state, which the daemon checks itself. Turns it
// started on another machine are not seen here; their reports wake it.
// Any other pane gets "".
func (c *Controller) HolderUpgradeBusy(p *pty.Pane) string {
	if p == nil || p.ProjectID != ProjectID {
		return ""
	}
	var mine *instance
	for _, inst := range c.instances() {
		if inst == nil {
			continue
		}
		if q, ok := c.PaneFor(inst.id); ok && q.ID == p.ID {
			mine = inst
			break
		}
	}
	if mine == nil {
		// A pane of the hidden project no orchestrator claims: leave it.
		return "not the pane of a known orchestrator"
	}
	if mine.reporter.Pending() {
		return "reports are waiting to be typed into it"
	}
	for _, q := range c.cfg.Manager.AllPanes() {
		if q.ID == p.ID {
			continue
		}
		t := q.CurrentTurn()
		if t.Origin != pty.OriginOrchestrator || t.Orchestrator.ID != mine.id ||
			(t.Orchestrator.Machine != "" && t.Orchestrator.Machine != c.cfg.Machine) {
			continue
		}
		if a := q.AgentState(); a == proto.AgentStateWorking || a == proto.AgentStateAttention || q.HasOpenPrompt() {
			return "a chat it started is still working"
		}
	}
	return ""
}
