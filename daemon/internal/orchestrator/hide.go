package orchestrator

// Hiding an orchestrator (#283, round 2): its tab goes away and it keeps
// running, unlike Close, which stops it. The first can be hidden too. At
// least one open orchestrator always stays visible, so the Orchestrate
// view always has a tab and outside notices always have somewhere to go.

import (
	"errors"
	"fmt"
	"log/slog"

	"github.com/rudie-verweij/reck-connect/proto"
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

// leaving is an orchestrator about to be closed or removed, as its chat
// stood when it went: what the first gets back if it was the last one
// standing in for it (#298).
type leaving struct {
	chat    string
	midTurn bool
}

// leavingOf notes orchestrator id before it is closed or removed.
func (c *Controller) leavingOf(id string) leaving {
	l := leaving{chat: c.chatIDFor(id)}
	if p, ok := c.PaneFor(id); ok {
		s := p.AgentState()
		l.midTurn = s == proto.AgentStateWorking || s == proto.AgentStateAttention
	}
	return l
}

// showFirstIfNoneVisible shows the first orchestrator again when closing
// or removing gone left none visible, so there is always a tab and a
// place for the outside notices. The notices gone had not read (all of
// them, if it went mid-turn) go back to the first instead of being lost.
// Called with c.mu held.
func (c *Controller) showFirstIfNoneVisible(gone leaving) {
	if len(c.Visible()) > 0 {
		return
	}
	if err := c.updateEntry(FirstID, func(e entry) entry { e.Hidden = false; return e }); err != nil {
		slog.Warn("orchestrator: show the first again", "err", err)
		return
	}
	if c.cfg.Inbox == nil || gone.chat == "" {
		return
	}
	if first := c.chatIDFor(FirstID); first != "" {
		if err := c.cfg.Inbox.Uncover(first, gone.chat, gone.midTurn); err != nil {
			slog.Warn("orchestrator: give the first back its notices", "err", err)
		}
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
// inbox notices while main is hidden (#283): every visible orchestrator.
// nil for any other chat, while main is visible (#339: it keeps its own,
// the others get only what they subscribe to), and while no orchestrator
// is visible, so main then keeps them.
func (c *Controller) InboxStandIns(chatID string) []string {
	if chatID == "" || chatID != c.chatIDFor(FirstID) {
		return nil
	}
	if e, ok := c.entryOf(FirstID); !ok || !e.Hidden {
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
