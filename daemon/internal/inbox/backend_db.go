package inbox

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/rudie-verweij/reck-connect/daemon/internal/db"
)

// OpenDB opens the machine's inbox kept in reck.db.
func OpenDB(d *db.DB, machine string, now func() time.Time) (*Store, error) {
	return openStore(dbBackend{d: d, machine: machine}, now)
}

// dbBackend keeps the state in the inbox_* tables and the messages in
// inbox_messages, all rows of one machine. A state save replaces the
// machine's state rows in one transaction, as the file store rewrites its
// one file: the state is small.
type dbBackend struct {
	d       *db.DB
	machine string
}

var stateTables = []string{"inboxes", "inbox_subscriptions", "inbox_reads", "inbox_covered",
	"inbox_formerly", "inbox_senders", "inbox_permissions", "inbox_flags"}

func (b dbBackend) loadState() (state, error) {
	st := withMaps(state{})
	q := func(query string, scan func(*sql.Rows) error) error {
		rows, err := b.d.W.Query(query, b.machine)
		if err != nil {
			return fmt.Errorf("inbox: load state: %w", err)
		}
		defer rows.Close()
		for rows.Next() {
			if err := scan(rows); err != nil {
				return fmt.Errorf("inbox: load state: %w", err)
			}
		}
		return rows.Err()
	}
	err := q(`SELECT name, coalesce(owner,''), paused, wait FROM inboxes WHERE machine = ?`, func(r *sql.Rows) error {
		var name string
		var in Inbox
		var wait sql.NullInt64
		if err := r.Scan(&name, &in.Owner, &in.Paused, &wait); err != nil {
			return err
		}
		in.Wait = intPtr(wait)
		st.Inboxes[name] = &in
		return nil
	})
	if err == nil {
		err = q(`SELECT inbox, chat_id FROM inbox_subscriptions WHERE machine = ? ORDER BY inbox, position`, func(r *sql.Rows) error {
			var name, chat string
			if err := r.Scan(&name, &chat); err != nil {
				return err
			}
			if in := st.Inboxes[name]; in != nil {
				in.Subscribers = append(in.Subscribers, chat)
			}
			return nil
		})
	}
	if err == nil {
		err = q(`SELECT chat_id, inbox, seq FROM inbox_reads WHERE machine = ?`, func(r *sql.Rows) error {
			return scanCursor(r, st.Read)
		})
	}
	if err == nil {
		err = q(`SELECT chat_id, inbox, seq FROM inbox_covered WHERE machine = ?`, func(r *sql.Rows) error {
			if st.Covered == nil {
				st.Covered = map[string]map[string]int{}
			}
			return scanCursor(r, st.Covered)
		})
	}
	if err == nil {
		err = q(`SELECT chat_id, old_id FROM inbox_formerly WHERE machine = ? ORDER BY chat_id, position`, func(r *sql.Rows) error {
			var chat, old string
			if err := r.Scan(&chat, &old); err != nil {
				return err
			}
			st.Formerly[chat] = append(st.Formerly[chat], old)
			return nil
		})
	}
	if err == nil {
		err = q(`SELECT id, coalesce(label,''), key_hash, scopes, coalesce(owner,''), coalesce(created_at,0), wait
			FROM inbox_senders WHERE machine = ? ORDER BY position`, func(r *sql.Rows) error {
			var x Sender
			var scopes string
			var created int64
			var wait sql.NullInt64
			if err := r.Scan(&x.ID, &x.Label, &x.KeyHash, &scopes, &x.Owner, &created, &wait); err != nil {
				return err
			}
			if err := json.Unmarshal([]byte(scopes), &x.Scopes); err != nil {
				return err
			}
			x.CreatedAt = db.FromMs(created)
			x.Wait = intPtr(wait)
			st.Senders = append(st.Senders, x)
			return nil
		})
	}
	if err == nil {
		err = q(`SELECT chat_id, perm FROM inbox_permissions WHERE machine = ?`, func(r *sql.Rows) error {
			var chat, perm string
			if err := r.Scan(&chat, &perm); err != nil {
				return err
			}
			st.Permissions[chat] = Permission(perm)
			return nil
		})
	}
	if err == nil {
		err = q(`SELECT read_since FROM inbox_flags WHERE machine = ?`, func(r *sql.Rows) error {
			return r.Scan(&st.ReadSince)
		})
	}
	if err != nil {
		return state{}, err
	}
	return st, nil
}

func scanCursor(r *sql.Rows, into map[string]map[string]int) error {
	var chat, inbox string
	var seq int
	if err := r.Scan(&chat, &inbox, &seq); err != nil {
		return err
	}
	if into[chat] == nil {
		into[chat] = map[string]int{}
	}
	into[chat][inbox] = seq
	return nil
}

func intPtr(n sql.NullInt64) *int {
	if !n.Valid {
		return nil
	}
	v := int(n.Int64)
	return &v
}

func nullInt(p *int) any {
	if p == nil {
		return nil
	}
	return *p
}

func nullStr(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func (b dbBackend) saveState(st state) error {
	tx, err := b.d.W.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := saveStateTx(tx, b.machine, st); err != nil {
		return err
	}
	return tx.Commit()
}

func saveStateTx(tx *sql.Tx, machine string, st state) error {
	for _, t := range stateTables {
		if _, err := tx.Exec(`DELETE FROM `+t+` WHERE machine = ?`, machine); err != nil {
			return err
		}
	}
	exec := func(query string, args ...any) error {
		_, err := tx.Exec(query, args...)
		return err
	}
	for name, in := range st.Inboxes {
		if in == nil {
			continue
		}
		if err := exec(`INSERT INTO inboxes(machine, name, owner, paused, wait) VALUES (?,?,?,?,?)`,
			machine, name, nullStr(in.Owner), in.Paused, nullInt(in.Wait)); err != nil {
			return err
		}
		for i, chat := range in.Subscribers {
			if err := exec(`INSERT INTO inbox_subscriptions(machine, inbox, chat_id, position) VALUES (?,?,?,?)
				ON CONFLICT DO NOTHING`, machine, name, chat, i); err != nil {
				return err
			}
		}
	}
	cursors := func(table string, m map[string]map[string]int) error {
		for chat, per := range m {
			for inbox, seq := range per {
				if err := exec(`INSERT INTO `+table+`(machine, chat_id, inbox, seq) VALUES (?,?,?,?)`, machine, chat, inbox, seq); err != nil {
					return err
				}
			}
		}
		return nil
	}
	if err := cursors("inbox_reads", st.Read); err != nil {
		return err
	}
	if err := cursors("inbox_covered", st.Covered); err != nil {
		return err
	}
	for chat, olds := range st.Formerly {
		for i, old := range olds {
			if err := exec(`INSERT INTO inbox_formerly(machine, chat_id, old_id, position) VALUES (?,?,?,?)
				ON CONFLICT DO NOTHING`, machine, chat, old, i); err != nil {
				return err
			}
		}
	}
	for i, x := range st.Senders {
		scopes, err := json.Marshal(x.Scopes)
		if err != nil {
			return err
		}
		if err := exec(`INSERT INTO inbox_senders(machine, id, label, key_hash, scopes, owner, created_at, wait, position)
			VALUES (?,?,?,?,?,?,?,?,?)`, machine, x.ID, x.Label, x.KeyHash, string(scopes), nullStr(x.Owner),
			db.NowMs(x.CreatedAt), nullInt(x.Wait), i); err != nil {
			return err
		}
	}
	for chat, perm := range st.Permissions {
		if err := exec(`INSERT INTO inbox_permissions(machine, chat_id, perm) VALUES (?,?,?)`, machine, chat, string(perm)); err != nil {
			return err
		}
	}
	return exec(`INSERT INTO inbox_flags(machine, read_since) VALUES (?,?)`, machine, st.ReadSince)
}

func (b dbBackend) loadLog() ([]Message, error) {
	rows, err := b.d.W.Query(`SELECT id, inbox, sender, coalesce(sender_chat,''), coalesce(status,''), coalesce(from_name,''),
		coalesce(title,''), coalesce(body,''), coalesce(url,''), coalesce(ref,''), at, turn_at
		FROM inbox_messages WHERE machine = ? ORDER BY seq`, b.machine)
	if err != nil {
		return nil, fmt.Errorf("inbox: load messages: %w", err)
	}
	defer rows.Close()
	var out []Message
	for rows.Next() {
		var m Message
		var at int64
		var turn sql.NullInt64
		if err := rows.Scan(&m.ID, &m.Inbox, &m.Sender, &m.SenderChat, &m.Status, &m.From, &m.Title, &m.Body,
			&m.URL, &m.Ref, &at, &turn); err != nil {
			return nil, fmt.Errorf("inbox: load messages: %w", err)
		}
		m.At = db.FromMs(at)
		if turn.Valid {
			m.TurnAt = db.FromMs(turn.Int64)
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

func (b dbBackend) appendLog(m Message) error {
	return insertMessage(b.d.W, b.machine, m, "")
}

func insertMessage(e interface {
	Exec(string, ...any) (sql.Result, error)
}, machine string, m Message, onConflict string) error {
	seq, err := strconv.Atoi(strings.TrimPrefix(m.ID, "inb-"))
	if err != nil {
		return fmt.Errorf("inbox: message id %q: %w", m.ID, err)
	}
	var turn any
	if !m.TurnAt.IsZero() {
		turn = db.NowMs(m.TurnAt)
	}
	_, err = e.Exec(`INSERT INTO inbox_messages(machine, id, seq, inbox, sender, sender_chat, status, from_name, title, body, url, ref, at, turn_at)
		VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?) `+onConflict, machine, m.ID, seq, m.Inbox, m.Sender, nullStr(m.SenderChat), nullStr(m.Status),
		m.From, m.Title, nullStr(m.Body), nullStr(m.URL), nullStr(m.Ref), db.NowMs(m.At), turn)
	if err != nil {
		return fmt.Errorf("inbox: write message: %w", err)
	}
	return nil
}

func (b dbBackend) close() error { return nil }
