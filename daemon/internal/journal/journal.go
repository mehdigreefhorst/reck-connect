// Package journal records every prompt, reply and turn of a chat in
// reck.db (the messages and turns tables) from the hook events the daemon
// gets per pane. It only writes: a failed write is logged, the events keep
// flowing, and what is in memory never names a row that is not stored.
package journal

import (
	"database/sql"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/rudie-verweij/reck-connect/daemon/internal/db"
	"github.com/rudie-verweij/reck-connect/daemon/internal/events"
)

// Event is one hook event of a chat, as the journal needs it.
type Event struct {
	Kind events.Kind
	At   time.Time // when it happened (a replayed event's own time)
	// Sender of a prompt: user, orchestrator:<id>, system.
	Sender string
	// Text: the prompt (user_prompt) or the reply (stop, stop_failure).
	Text string
}

// Journal keeps each chat's running turn in memory; the rows in reck.db.
type Journal struct {
	d     *db.DB
	mu    sync.Mutex
	chats map[string]*chatState
}

type chatState struct {
	open *openTurn
	// queued are turns whose prompt came while a turn ran: Claude Code
	// runs them after it, so each starts at the Stop before it.
	queued []int64
	// firstSeen is the first event since the last turn ended: the start
	// of a turn no prompt started.
	firstSeen time.Time
	// lastEnded is the turn the next prompt answers, until it does.
	lastEnded int64
}

type openTurn struct {
	id       int64
	waitFrom time.Time // a permission prompt on screen since; zero none
	waitMs   int64
}

func New(d *db.DB) *Journal {
	return &Journal{d: d, chats: map[string]*chatState{}}
}

// Event records e for the chat.
func (j *Journal) Event(chatID string, e Event) {
	j.mu.Lock()
	defer j.mu.Unlock()
	s := j.chats[chatID]
	if s == nil {
		s = &chatState{}
		j.chats[chatID] = s
	}
	var err error
	switch e.Kind {
	case events.KindUserPrompt:
		err = j.prompt(chatID, s, e)
	case events.KindPermissionRequest, events.KindElicitation:
		if s.open != nil && s.open.waitFrom.IsZero() {
			s.open.waitFrom = e.At
		}
		s.seen(e.At)
	case events.KindStop, events.KindStopFailure, events.KindUserInterrupt:
		err = j.end(chatID, s, e)
	default:
		if s.open != nil {
			s.open.stopWaiting(e.At)
		}
		s.seen(e.At)
	}
	if err != nil {
		slog.Warn("journal: could not record a chat event in reck.db", "chat", chatID, "kind", e.Kind, "err", err)
	}
}

func (s *chatState) seen(at time.Time) {
	if s.open == nil && s.firstSeen.IsZero() {
		s.firstSeen = at
	}
}

func (o *openTurn) stopWaiting(at time.Time) {
	if o.waitFrom.IsZero() {
		return
	}
	if d := at.Sub(o.waitFrom).Milliseconds(); d > 0 {
		o.waitMs += d
	}
	o.waitFrom = time.Time{}
}

func (j *Journal) prompt(chatID string, s *chatState, e Event) error {
	tx, err := j.d.W.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	answers := s.lastEnded
	if s.open != nil {
		answers = s.open.id
	}
	if answers != 0 {
		if _, err := tx.Exec(`UPDATE turns SET next_message_at = ?, answered_by = ? WHERE id = ? AND next_message_at IS NULL`,
			db.NowMs(e.At), e.Sender, answers); err != nil {
			return err
		}
	}
	var started any
	if s.open == nil {
		started = db.NowMs(e.At)
	}
	id, err := insertTurn(tx, chatID, e.Sender, started)
	if err != nil {
		return err
	}
	if err := insertMessage(tx, chatID, id, "sent", e.Sender, e.Text, e.At); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	if s.open != nil {
		s.queued = append(s.queued, id)
	} else {
		s.open = &openTurn{id: id}
	}
	s.lastEnded, s.firstSeen = 0, time.Time{}
	return nil
}

func (j *Journal) end(chatID string, s *chatState, e Event) error {
	if s.open == nil && e.Kind == events.KindUserInterrupt {
		s.firstSeen = time.Time{}
		return nil
	}
	tx, err := j.d.W.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	turn := s.open
	if turn == nil {
		// A turn no prompt started: an inbox notice, a task's notification.
		started := e.At
		if !s.firstSeen.IsZero() {
			started = s.firstSeen
		}
		id, err := insertTurn(tx, chatID, "system", db.NowMs(started))
		if err != nil {
			return err
		}
		turn = &openTurn{id: id}
	}
	waitMs := turn.waitMs
	if !turn.waitFrom.IsZero() {
		if d := e.At.Sub(turn.waitFrom).Milliseconds(); d > 0 {
			waitMs += d
		}
	}
	if _, err := tx.Exec(`UPDATE turns SET ended_at = ?, outcome = ?, permission_wait_ms = ? WHERE id = ?`,
		db.NowMs(e.At), outcomeOf(e.Kind), waitMs, turn.id); err != nil {
		return err
	}
	if e.Text != "" && e.Kind != events.KindUserInterrupt {
		if err := insertMessage(tx, chatID, turn.id, "reply", "agent", e.Text, e.At); err != nil {
			return err
		}
	}
	if len(s.queued) > 0 {
		if _, err := tx.Exec(`UPDATE turns SET started_at = ? WHERE id = ?`, db.NowMs(e.At), s.queued[0]); err != nil {
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	s.open, s.lastEnded, s.firstSeen = nil, turn.id, time.Time{}
	if len(s.queued) > 0 {
		s.open = &openTurn{id: s.queued[0]}
		s.queued = s.queued[1:]
	}
	return nil
}

func outcomeOf(k events.Kind) string {
	switch k {
	case events.KindStopFailure:
		return "error"
	case events.KindUserInterrupt:
		return "interrupted"
	}
	return "done"
}

func insertTurn(tx *sql.Tx, chatID, sender string, started any) (int64, error) {
	res, err := tx.Exec(`INSERT INTO turns(chat_id, sender, started_at) VALUES (?,?,?)`, chatID, sender, started)
	if err != nil {
		return 0, fmt.Errorf("journal: turn: %w", err)
	}
	return res.LastInsertId()
}

func insertMessage(tx *sql.Tx, chatID string, turnID int64, role, sender, text string, at time.Time) error {
	_, err := tx.Exec(`INSERT INTO messages(chat_id, turn_id, role, sender, text, at) VALUES (?,?,?,?,?,?)`,
		chatID, turnID, role, sender, text, db.NowMs(at))
	if err != nil {
		return fmt.Errorf("journal: message: %w", err)
	}
	return nil
}
