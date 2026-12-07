package orchestrator

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"time"

	"github.com/rudie-verweij/reck-connect/daemon/internal/db"
)

// dbState keeps the list in orchestrators and the placed chats in
// orchestrator_chats (placed = 1), per machine. A removed orchestrator
// keeps its row, marked removed_at.
type dbState struct {
	d       *db.DB
	machine string
}

func (s dbState) loadList() ([]entry, error) {
	rows, err := s.d.R.Query(`SELECT id, name, coalesce(session_id,''), adopted, closed, hidden, permissions
		FROM orchestrators WHERE machine = ? AND removed_at IS NULL ORDER BY sort, rowid`, s.machine)
	if err != nil {
		return []entry{lockedEntry(entry{ID: FirstID, Name: firstName})}, fmt.Errorf("orchestrator: load list: %w", err)
	}
	defer rows.Close()
	var decoded []entry
	for rows.Next() {
		var e entry
		var perms sql.NullString
		if err := rows.Scan(&e.ID, &e.Name, &e.SessionID, &e.Adopted, &e.Closed, &e.Hidden, &perms); err != nil {
			return []entry{lockedEntry(entry{ID: FirstID, Name: firstName})}, err
		}
		if perms.Valid {
			var p Permissions
			if json.Unmarshal([]byte(perms.String), &p) != nil || p.Validate() != nil {
				// As with the file: damaged permissions never widen what
				// the user narrowed, and it waits closed until looked at.
				e = lockedEntry(e)
				e.Closed = e.ID != FirstID
			} else {
				e.Permissions = &p
			}
		}
		decoded = append(decoded, e)
	}
	if err := rows.Err(); err != nil {
		return []entry{lockedEntry(entry{ID: FirstID, Name: firstName})}, err
	}
	return normalizeEntries(decoded), nil
}

func (s dbState) saveList(entries []entry) error {
	tx, err := s.d.W.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := saveListTx(tx, s.machine, entries, time.Now()); err != nil {
		return err
	}
	return tx.Commit()
}

// saveListTx writes the entries. It never marks a row missing from them
// removed: after a failed read the list in memory is the first alone, and
// saving it must not lose the others. Only forgetView (Remove) removes.
func saveListTx(tx *sql.Tx, machine string, entries []entry, now time.Time) error {
	ms := db.NowMs(now)
	for i, e := range entries {
		var perms any
		if e.Permissions != nil {
			raw, err := json.Marshal(e.Permissions)
			if err != nil {
				return err
			}
			perms = string(raw)
		}
		_, err := tx.Exec(`INSERT INTO orchestrators(machine, id, name, session_id, adopted, closed, hidden, permissions, sort, created_at, updated_at)
			VALUES (?1,?2,?3,?4,?5,?6,?7,?8,?9,?10,?10)
			ON CONFLICT(machine, id) DO UPDATE SET name=excluded.name, session_id=excluded.session_id,
			  adopted=excluded.adopted, closed=excluded.closed, hidden=excluded.hidden,
			  permissions=excluded.permissions, sort=excluded.sort, updated_at=excluded.updated_at, removed_at=NULL`,
			machine, e.ID, e.Name, nullable(e.SessionID), e.Adopted, e.Closed, e.Hidden, perms, i, ms)
		if err != nil {
			return fmt.Errorf("orchestrator: save %s: %w", e.ID, err)
		}
	}
	return nil
}

// ensureRow gives an orchestrator a row before its panel gets any: the
// first orchestrator has none until the list is first saved.
func ensureRow(tx interface {
	Exec(string, ...any) (sql.Result, error)
}, machine, id string, now time.Time) error {
	name := id
	if id == FirstID {
		name = firstName
	}
	ms := db.NowMs(now)
	_, err := tx.Exec(`INSERT INTO orchestrators(machine, id, name, created_at, updated_at) VALUES (?,?,?,?,?)
		ON CONFLICT(machine, id) DO NOTHING`, machine, id, name, ms, ms)
	return err
}

func (s dbState) newView(id string) (*View, error) {
	placed, err := s.placed(id)
	if err != nil {
		return nil, err
	}
	return &View{placed: placed, persist: func(placed []string) error {
		tx, err := s.d.W.Begin()
		if err != nil {
			return err
		}
		defer tx.Rollback()
		if err := savePlacedTx(tx, s.machine, id, placed, time.Now()); err != nil {
			return err
		}
		return tx.Commit()
	}}, nil
}

func (s dbState) placed(id string) ([]string, error) {
	rows, err := s.d.R.Query(`SELECT chat_id FROM orchestrator_chats
		WHERE machine = ? AND orchestrator_id = ? AND placed = 1 ORDER BY position, rowid`, s.machine, id)
	if err != nil {
		return nil, fmt.Errorf("orchestrator %s: placed chats: %w", id, err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var c string
		if err := rows.Scan(&c); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// savePlacedTx makes placed the orchestrator's placed chats, in order.
// Rows the app still shows stay, unplaced; rows with neither flag go.
func savePlacedTx(tx *sql.Tx, machine, id string, placed []string, now time.Time) error {
	ms := db.NowMs(now)
	if err := ensureRow(tx, machine, id, now); err != nil {
		return err
	}
	if _, err := tx.Exec(`UPDATE orchestrator_chats SET placed = 0, updated_at = ? WHERE machine = ? AND orchestrator_id = ? AND placed = 1`,
		ms, machine, id); err != nil {
		return err
	}
	for i, chat := range placed {
		if _, err := tx.Exec(`INSERT INTO orchestrator_chats(machine, orchestrator_id, chat_id, placed, position, updated_at)
			VALUES (?,?,?,1,?,?) ON CONFLICT(machine, orchestrator_id, chat_id) DO UPDATE SET placed=1, position=excluded.position, updated_at=excluded.updated_at`,
			machine, id, chat, i, ms); err != nil {
			return fmt.Errorf("orchestrator %s: place %s: %w", id, chat, err)
		}
	}
	_, err := tx.Exec(`DELETE FROM orchestrator_chats WHERE machine = ? AND orchestrator_id = ? AND placed = 0 AND shown = 0`, machine, id)
	return err
}

// forgetView is a removed orchestrator's end in reck.db: its row stays,
// marked removed, and its panel goes.
func (s dbState) forgetView(id string) error {
	tx, err := s.d.W.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`UPDATE orchestrators SET removed_at = ? WHERE machine = ? AND id = ? AND removed_at IS NULL`,
		db.NowMs(time.Now()), s.machine, id); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM orchestrator_chats WHERE machine = ? AND orchestrator_id = ?`, s.machine, id); err != nil {
		return err
	}
	return tx.Commit()
}

func nullable(s string) any {
	if s == "" {
		return nil
	}
	return s
}
