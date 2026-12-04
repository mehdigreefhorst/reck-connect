package delivery

import (
	"errors"
	"time"

	"github.com/rudie-verweij/reck-connect/daemon/internal/chats"
	"github.com/rudie-verweij/reck-connect/daemon/internal/pty"
	"github.com/rudie-verweij/reck-connect/proto"
)

// ChannelStartGrace is how long after a Claude chat starts its Reck
// channel is waited for before falling back to typing.
const ChannelStartGrace = 30 * time.Second

// Panes is Chats over the daemon's panes.
type Panes struct {
	M      *pty.Manager
	Lister *chats.Lister
	// Channels: Claude chats are started with the Reck channel.
	Channels bool
}

func (c Panes) pane(chatID string) (*pty.Pane, proto.Chat, error) {
	chat, err := c.Lister.Find(chatID)
	if err != nil {
		return nil, chat, err
	}
	if chat.PaneID == "" {
		return nil, chat, nil
	}
	p, ok := c.M.PaneByID(chat.PaneID)
	if !ok || p.State() == proto.PaneStateExited {
		return nil, chat, nil
	}
	return p, chat, nil
}

func (c Panes) Locate(chatID string) (Target, string, bool) {
	p, _, err := c.pane(chatID)
	if err != nil || p == nil {
		return nil, "", false
	}
	return chats.NewPaneTypist(c.M, p), p.ID, true
}

func (c Panes) Wake(chatID string) {
	if p, _, err := c.pane(chatID); err == nil && p != nil {
		_ = c.M.WakePane(p.ID)
	}
}

// Resume starts a closed chat. The orchestrators' chats are left to their
// controller, which keeps them running.
func (c Panes) Resume(chatID string) error {
	_, chat, err := c.pane(chatID)
	switch {
	case errors.Is(err, chats.ErrNotFound) || errors.Is(err, chats.ErrMalformedID):
		return ErrGone
	case err != nil:
		return err
	case pty.IsHiddenProjectID(chat.ProjectID):
		return errors.New("an orchestrator's chat is started by its controller")
	case chat.SessionID == "":
		return ErrGone // a closed Codex chat cannot be found again
	}
	_, err = c.M.ResumeSession(chat.ProjectID, chat.SessionID)
	if errors.Is(err, pty.ErrSessionAlreadyLive) {
		return nil
	}
	return err
}

func (c Panes) AwaitChannel(paneID string) bool {
	if !c.Channels {
		return false
	}
	p, ok := c.M.PaneByID(paneID)
	return ok && p.Kind == proto.PaneKindClaude && time.Since(p.StartedAt()) < ChannelStartGrace
}
