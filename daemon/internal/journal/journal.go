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
	// Text is the prompt (user_prompt).
	Text string
	// Reply gives the reply text of a stop; run on the journal's worker,
	// so a slow transcript read delays no hook. Nil: none.
	Reply func() string
	// Fresh: the pane had no turn running when this prompt was submitted,
	// so a turn the journal still has open ended unseen (an interrupt).
	Fresh bool
	// Replayed: spooled while no daemon was up, applied late.
	Replayed bool
}

// maxQueued bounds the prompts waiting behind a running turn (as the
// pane bounds its open turns).
const maxQueued = 8

// queueSize bounds the events waiting for the worker.
const queueSize = 1024

// Journal records on a worker goroutine of its own; each chat's running
// turn lives there in memory, the rows in reck.db.
type Journal struct {
	d     *db.DB
	chats map[string]*chatState // the worker's only

	mu     sync.Mutex // guards closed and sends on queue
	closed bool
	queue  chan func()
	done   chan struct{}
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
	// newest is the latest event time applied; older replays are skipped.
	newest time.Time
}

type openTurn struct {
	id       int64
	waitFrom time.Time // a permission prompt on screen since; zero none
	waitMs   int64
}

func New(d *db.DB) *Journal {
	j := &Journal{d: d, chats: map[string]*chatState{}, queue: make(chan func(), queueSize), done: make(chan struct{})}
	go func() {
		defer close(j.done)
		for job := range j.queue {
			job()
		}
	}()
	return j
}

// Event queues e for the chat; it never waits for the database. With the
// queue full the event is dropped and logged.
func (j *Journal) Event(chatID string, e Event) {
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.closed {
		return
	}
	select {
	case j.queue <- func() { j.apply(chatID, e) }:
	default:
		slog.Warn("journal: queue full; a chat event is not recorded", "chat", chatID, "kind", e.Kind)
	}
}

// Flush waits until every event queued before it is recorded.
func (j *Journal) Flush() {
	ch := make(chan struct{})
	j.mu.Lock()
	if j.closed {
		j.mu.Unlock()
		return
	}
	j.queue <- func() { close(ch) }
	j.mu.Unlock()
	<-ch
}

// Close records what is queued and stops the worker.
func (j *Journal) Close() {
	j.mu.Lock()
	if !j.closed {
		j.closed = true
		close(j.queue)
	}
	j.mu.Unlock()
	<-j.done
}

func (j *Journal) apply(chatID string, e Event) {
	s := j.chats[chatID]
	if s == nil {
		s = &chatState{}
		j.chats[chatID] = s
	}
	if e.Replayed && e.At.Before(s.newest) {
		return // the chat has moved on: applying it would shift its turns
	}
	if e.At.After(s.newest) {
		s.newest = e.At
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
	closing := s.open != nil && (e.Fresh || len(s.queued) >= maxQueued)
	if closing {
		// The pane runs no turn: the open one (and any queued) ended
		// unseen, by an interrupt or a crash.
		ids := append([]int64{s.open.id}, s.queued...)
		for _, id := range ids {
			if _, err := tx.Exec(`UPDATE turns SET ended_at = ?, outcome = 'interrupted', started_at = coalesce(started_at, ?),
				permission_wait_ms = permission_wait_ms + ? WHERE id = ?`, db.NowMs(e.At), db.NowMs(e.At), s.open.waitTotal(e.At), id); err != nil {
				return err
			}
		}
	}
	running := s.open != nil && !closing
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
	if !running {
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
	if running {
		s.queued = append(s.queued, id)
	} else {
		s.open, s.queued = &openTurn{id: id}, nil
	}
	s.lastEnded, s.firstSeen = 0, time.Time{}
	return nil
}

func (j *Journal) end(chatID string, s *chatState, e Event) error {
	if s.open == nil && e.Kind == events.KindUserInterrupt {
		s.firstSeen = time.Time{}
		return nil
	}
	reply := ""
	if e.Reply != nil && e.Kind != events.KindUserInterrupt {
		reply = e.Reply()
	}
	if s.open == nil && s.firstSeen.IsZero() && s.lastEnded != 0 {
		// A second Stop with nothing since the first: a Stop hook that
		// kept the turn going. It is the same turn, ending later.
		return j.extend(chatID, s.lastEnded, e, reply)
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
	if _, err := tx.Exec(`UPDATE turns SET ended_at = ?, outcome = ?, permission_wait_ms = ? WHERE id = ?`,
		db.NowMs(e.At), outcomeOf(e.Kind), turn.waitTotal(e.At), turn.id); err != nil {
		return err
	}
	if reply != "" {
		if err := insertMessage(tx, chatID, turn.id, "reply", "agent", reply, e.At); err != nil {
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

// waitTotal is the turn's permission wait up to at.
func (o *openTurn) waitTotal(at time.Time) int64 {
	w := o.waitMs
	if !o.waitFrom.IsZero() {
		if d := at.Sub(o.waitFrom).Milliseconds(); d > 0 {
			w += d
		}
	}
	return w
}

func (j *Journal) extend(chatID string, turnID int64, e Event, reply string) error {
	tx, err := j.d.W.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`UPDATE turns SET ended_at = ?, outcome = ? WHERE id = ?`, db.NowMs(e.At), outcomeOf(e.Kind), turnID); err != nil {
		return err
	}
	if reply != "" {
		if err := insertMessage(tx, chatID, turnID, "reply", "agent", reply, e.At); err != nil {
			return err
		}
	}
	return tx.Commit()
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
