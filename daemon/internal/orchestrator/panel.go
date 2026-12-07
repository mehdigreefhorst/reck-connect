package orchestrator

import (
	"errors"
	"time"

	"github.com/rudie-verweij/reck-connect/daemon/internal/artifacts"
	"github.com/rudie-verweij/reck-connect/proto"
)

// ErrNoDatabase: the panel and the strip query need reck.db, which this
// daemon does not keep (the Mac, or a station running without it).
var ErrNoDatabase = errors.New("the orchestrator panel needs reck.db, which this daemon does not keep")

func (c *Controller) dbStore() (dbState, error) {
	if s, ok := c.store.(dbState); ok {
		return s, nil
	}
	return dbState{}, ErrNoDatabase
}

// SetPanel records the chats the app's side panel shows for orchestrator
// id: they are marked shown, every other row unshown; rows neither placed
// nor shown go. What the orchestrator placed is not changed.
func (c *Controller) SetPanel(id string, chatIDs []string) error {
	s, err := c.dbStore()
	if err != nil {
		return err
	}
	if c.ViewFor(id) == nil {
		return ErrUnknownOrchestrator
	}
	tx, err := s.d.W.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	now := time.Now()
	if err := ensureRow(tx, s.machine, id, now); err != nil {
		return err
	}
	ms := now.UnixMilli()
	if _, err := tx.Exec(`UPDATE orchestrator_chats SET shown = 0 WHERE machine = ? AND orchestrator_id = ?`, s.machine, id); err != nil {
		return err
	}
	for _, chat := range chatIDs {
		if chat == "" {
			continue
		}
		if _, err := tx.Exec(`INSERT INTO orchestrator_chats(machine, orchestrator_id, chat_id, shown, updated_at)
			VALUES (?,?,?,1,?) ON CONFLICT(machine, orchestrator_id, chat_id) DO UPDATE SET shown = 1, updated_at = excluded.updated_at`,
			s.machine, id, chat, ms); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(`DELETE FROM orchestrator_chats WHERE machine = ? AND orchestrator_id = ? AND placed = 0 AND shown = 0`, s.machine, id); err != nil {
		return err
	}
	return tx.Commit()
}

// ArtifactStrip is orchestrator id's artifact strip: the chips of the
// chats in its panel and of its own chat, at most limit.
func (c *Controller) ArtifactStrip(id string, limit int) ([]proto.OrchArtifact, error) {
	s, err := c.dbStore()
	if err != nil {
		return nil, err
	}
	if c.ViewFor(id) == nil {
		return nil, ErrUnknownOrchestrator
	}
	return artifacts.OrchestratorStrip(s.d, s.machine, id, c.chatIDFor(id), limit)
}
