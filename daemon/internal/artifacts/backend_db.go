package artifacts

import (
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/rudie-verweij/reck-connect/daemon/internal/db"
	"github.com/rudie-verweij/reck-connect/proto"
)

// NewDBStore keeps the lists in reck.db: artifacts and chat_artifacts.
// Nothing is dropped: the limit applies when listing, and a chip taken off
// keeps its row, marked removed.
func NewDBStore(d *db.DB, machine string) *Store {
	return &Store{b: dbBackend{d: d, machine: machine}}
}

// ChatID is the chat id a Claude session's artifacts are kept under, the
// same as the chats table's (sessions.ChatRowID).
func ChatID(machine, projectID, sessionID string) string {
	return machine + "|" + projectID + "|s:" + sessionID
}

type dbBackend struct {
	d       *db.DB
	machine string
}

const stripQuery = `SELECT a.url, coalesce(a.title,''), coalesce(a.slug,''), ca.updated_at
	FROM chat_artifacts ca JOIN artifacts a ON a.id = ca.artifact_id
	WHERE ca.chat_id = ? AND ca.removed_at IS NULL
	ORDER BY ca.updated_at DESC, ca.arrival DESC`

type querier interface {
	Query(query string, args ...any) (*sql.Rows, error)
}

func listChat(q querier, chatID string, limit int) ([]proto.PaneArtifact, error) {
	query, args := stripQuery, []any{chatID}
	if limit > 0 {
		query += ` LIMIT ?`
		args = append(args, limit)
	}
	rows, err := q.Query(query, args...)
	if err != nil {
		return nil, fmt.Errorf("artifacts: list %s: %w", chatID, err)
	}
	defer rows.Close()
	out := []proto.PaneArtifact{}
	for rows.Next() {
		var a proto.PaneArtifact
		var ms int64
		if err := rows.Scan(&a.URL, &a.Title, &a.Slug, &ms); err != nil {
			return nil, err
		}
		a.UpdatedAt = db.FromMs(ms)
		out = append(out, a)
	}
	return out, rows.Err()
}

func (b dbBackend) list(projectID, sessionID string, limit int) ([]proto.PaneArtifact, error) {
	return listChat(b.d.R, ChatID(b.machine, projectID, sessionID), limit)
}

func (b dbBackend) upsert(projectID, sessionID string, a proto.PaneArtifact, limit int, at time.Time) ([]proto.PaneArtifact, error) {
	chat := ChatID(b.machine, projectID, sessionID)
	tx, err := b.d.W.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	if err := upsertTx(tx, chat, a, at); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return b.list(projectID, sessionID, limit)
}

// upsertTx records one publish of a by chat at `at`, with the rules of the
// file store's merge: the newer publish gives the title, the URL and the
// time; either fills what the other lacks; a removed chip comes back only
// for a publish newer than its removal.
func upsertTx(tx *sql.Tx, chat string, a proto.PaneArtifact, at time.Time) error {
	ms := db.NowMs(at)
	id, stored, found, err := findArtifact(tx, a)
	if err != nil {
		return err
	}
	if !found {
		res, err := tx.Exec(`INSERT INTO artifacts(url, slug, title, created_at, updated_at) VALUES (?,?,?,?,?)`,
			a.URL, nullable(a.Slug), CleanTitle(a.Title), ms, ms)
		if err != nil {
			return fmt.Errorf("artifacts: insert %s: %w", a.URL, err)
		}
		if id, err = res.LastInsertId(); err != nil {
			return err
		}
	} else {
		a.UpdatedAt = at.UTC()
		m := merge(stored, a)
		m.Title = CleanTitle(m.Title)
		if _, err := tx.Exec(`UPDATE artifacts SET url=?, slug=?, title=?, updated_at=max(coalesce(updated_at,0), ?) WHERE id=?`,
			m.URL, nullable(m.Slug), m.Title, ms, id); err != nil {
			return fmt.Errorf("artifacts: update %s: %w", a.URL, err)
		}
	}
	_, err = tx.Exec(`INSERT INTO chat_artifacts(chat_id, artifact_id, first_at, updated_at, arrival)
		VALUES (?1, ?2, ?3, ?3, (SELECT coalesce(max(arrival),0)+1 FROM chat_artifacts WHERE chat_id = ?1))
		ON CONFLICT(chat_id, artifact_id) DO UPDATE SET
		  first_at   = min(first_at, excluded.first_at),
		  arrival    = CASE WHEN excluded.updated_at >= updated_at THEN excluded.arrival ELSE arrival END,
		  removed_at = CASE WHEN removed_at IS NOT NULL AND excluded.updated_at > removed_at THEN NULL ELSE removed_at END,
		  updated_at = max(updated_at, excluded.updated_at)`, chat, id, ms)
	if err != nil {
		return fmt.Errorf("artifacts: link %s to %s: %w", a.URL, chat, err)
	}
	return nil
}

// findArtifact finds the row for a by its URL, else by its slug.
func findArtifact(tx *sql.Tx, a proto.PaneArtifact) (int64, proto.PaneArtifact, bool, error) {
	var id, ms int64
	var s proto.PaneArtifact
	err := tx.QueryRow(`SELECT id, url, coalesce(slug,''), coalesce(title,''), coalesce(updated_at,0) FROM artifacts WHERE url = ?`, a.URL).
		Scan(&id, &s.URL, &s.Slug, &s.Title, &ms)
	if errors.Is(err, sql.ErrNoRows) && a.Slug != "" {
		err = tx.QueryRow(`SELECT id, url, coalesce(slug,''), coalesce(title,''), coalesce(updated_at,0) FROM artifacts WHERE slug = ? ORDER BY updated_at DESC LIMIT 1`, a.Slug).
			Scan(&id, &s.URL, &s.Slug, &s.Title, &ms)
	}
	if errors.Is(err, sql.ErrNoRows) {
		return 0, s, false, nil
	}
	if err != nil {
		return 0, s, false, fmt.Errorf("artifacts: find %s: %w", a.URL, err)
	}
	s.UpdatedAt = db.FromMs(ms)
	return id, s, true, nil
}

func (b dbBackend) remove(projectID, sessionID, ref string, at time.Time) ([]proto.PaneArtifact, bool, error) {
	chat := ChatID(b.machine, projectID, sessionID)
	ref = strings.TrimSpace(ref)
	tx, err := b.d.W.Begin()
	if err != nil {
		return nil, false, err
	}
	defer tx.Rollback()
	live, err := listChat(tx, chat, 0)
	if err != nil {
		return nil, false, err
	}
	removed := false
	ms := db.NowMs(at)
	for _, e := range live {
		if !matches(e, ref) {
			continue
		}
		res, err := tx.Exec(`UPDATE chat_artifacts SET removed_at = ?1
			WHERE chat_id = ?2 AND updated_at <= ?1 AND artifact_id = (SELECT id FROM artifacts WHERE url = ?3)`, ms, chat, e.URL)
		if err != nil {
			return nil, false, fmt.Errorf("artifacts: remove %s: %w", e.URL, err)
		}
		if n, _ := res.RowsAffected(); n > 0 {
			removed = true
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, false, err
	}
	list, err := b.list(projectID, sessionID, 0)
	return list, removed, err
}

func nullable(s string) any {
	if s == "" {
		return nil
	}
	return s
}
