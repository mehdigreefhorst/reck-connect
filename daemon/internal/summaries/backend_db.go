package summaries

import (
	"database/sql"
	"fmt"

	"github.com/rudie-verweij/reck-connect/daemon/internal/db"
)

// NewDBStore is the machine's summaries kept in reck.db.
func NewDBStore(d *db.DB, machine string) *Store {
	return &Store{b: dbBackend{d: d, machine: machine}}
}

type dbBackend struct {
	d       *db.DB
	machine string
}

// chatID is the chat's id (chats.MakeID, which summaries cannot import).
func chatID(machine, projectID, sessionID string) string {
	return machine + "|" + projectID + "|s:" + sessionID
}

type execer interface {
	Exec(string, ...any) (sql.Result, error)
}

func insertEntry(e execer, machine, projectID, sessionID string, x Entry) error {
	var since any
	if !x.Since.IsZero() {
		since = db.NowMs(x.Since)
	}
	_, err := e.Exec(`INSERT INTO summaries(machine, project_id, chat_id, at, since, trigger, outcome, kind, text, model,
		input_tokens, cache_read, anchor, slot) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		machine, projectID, chatID(machine, projectID, sessionID), db.NowMs(x.At), since, x.Trigger, x.Outcome, x.Kind,
		x.Text, x.Model, x.InputTokens, x.CacheRead, x.Anchor, x.Slot)
	if err != nil {
		return fmt.Errorf("summaries: write: %w", err)
	}
	return nil
}

func (b dbBackend) append(projectID, sessionID string, e Entry) error {
	return insertEntry(b.d.W, b.machine, projectID, sessionID, e)
}

func (b dbBackend) entries(projectID, sessionID string) ([]Entry, error) {
	rows, err := b.d.R.Query(`SELECT at, since, coalesce(trigger,''), coalesce(outcome,''), coalesce(kind,''),
		coalesce(text,''), coalesce(model,''), coalesce(input_tokens,0), coalesce(cache_read,0),
		coalesce(anchor,''), coalesce(slot,'') FROM summaries WHERE chat_id = ? ORDER BY at, id`,
		chatID(b.machine, projectID, sessionID))
	if err != nil {
		return nil, fmt.Errorf("summaries: read: %w", err)
	}
	defer rows.Close()
	var out []Entry
	for rows.Next() {
		var e Entry
		var at int64
		var since sql.NullInt64
		if err := rows.Scan(&at, &since, &e.Trigger, &e.Outcome, &e.Kind, &e.Text, &e.Model, &e.InputTokens,
			&e.CacheRead, &e.Anchor, &e.Slot); err != nil {
			return nil, fmt.Errorf("summaries: read: %w", err)
		}
		e.At = db.FromMs(at)
		if since.Valid {
			e.Since = db.FromMs(since.Int64)
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

func (b dbBackend) removeProject(projectID string) error {
	_, err := b.d.W.Exec(`DELETE FROM summaries WHERE machine = ? AND project_id = ?`, b.machine, projectID)
	return err
}
