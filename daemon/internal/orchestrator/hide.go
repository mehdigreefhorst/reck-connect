package orchestrator

// Hiding an orchestrator (#283, round 2): its tab goes away and it keeps
// running, unlike Close, which stops it. The first can be hidden too. At
// least one open orchestrator always stays visible, so the Orchestrate
// view always has a tab and outside notices always have somewhere to go.

import (
	"errors"
	"fmt"
	"log/slog"
)

// ErrLastVisible: hiding this one would leave no orchestrator visible.
var ErrLastVisible = errors.New("at least one open orchestrator stays visible")

// SetHidden hides or shows orchestrator id.
func (c *Controller) SetHidden(id string, hidden bool) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	e, ok := c.entryOf(id)
	if !ok {
		return fmt.Errorf("%w: %s", ErrUnknownOrchestrator, id)
	}
	if e.Hidden == hidden {
		return nil
	}
	if hidden && !e.Closed && len(c.Visible()) <= 1 {
		return ErrLastVisible
	}
	if err := c.updateEntry(id, func(e entry) entry { e.Hidden = hidden; return e }); err != nil {
		return fmt.Errorf("orchestrator: hide: %w", err)
	}
	c.peers.Broadcast()
	return nil
}

// showFirstIfNoneVisible shows the first orchestrator again when closing
// or removing another left none visible, so there is always a tab and a
// place for the outside notices. Called with c.mu held.
func (c *Controller) showFirstIfNoneVisible() {
	if len(c.Visible()) > 0 {
		return
	}
	if err := c.updateEntry(FirstID, func(e entry) entry { e.Hidden = false; return e }); err != nil {
		slog.Warn("orchestrator: show the first again", "err", err)
	}
}

// Visible lists the ids of the open orchestrators that are not hidden,
// the first first.
func (c *Controller) Visible() []string {
	var out []string
	for _, i := range c.List() {
		if !i.Closed && !i.Hidden {
			out = append(out, i.ID)
		}
	}
	return out
}

// InboxStandIns names the chats that get the main orchestrator's named
// inbox notices (#283): every visible orchestrator, main included when it
// is visible. nil for any other chat, and while no orchestrator is
// visible, so main then keeps them.
func (c *Controller) InboxStandIns(chatID string) []string {
	if chatID == "" || chatID != c.chatIDFor(FirstID) {
		return nil
	}
	var out []string
	for _, id := range c.Visible() {
		if cid := c.chatIDFor(id); cid != "" {
			out = append(out, cid)
		}
	}
	return out
}
