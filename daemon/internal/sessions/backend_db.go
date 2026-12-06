package sessions

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"reflect"
	"time"

	"github.com/rudie-verweij/reck-connect/daemon/internal/db"
	"github.com/rudie-verweij/reck-connect/proto"
)

// NewDBStore is a Store kept in reck.db's chats table, for one machine.
func NewDBStore(d *db.DB, machine string) *Store {
	return &Store{backend: dbBackend{d: d, machine: machine}}
}

// ChatRowID is the chats-table key of an entry: the chat id Reck uses
// everywhere for a Claude session (<machine>|<project>|s:<session>, the
// format of chats.MakeID, which imports this package), and
// <machine>|<project>|k:<slot> for shell and codex slots.
func ChatRowID(machine, projectID string, e Entry) string {
	if e.Kind == proto.PaneKindShell || e.Kind == proto.PaneKindCodex {
		return machine + "|" + projectID + "|k:" + e.SlotID
	}
	return machine + "|" + projectID + "|s:" + e.SessionID
}

type dbBackend struct {
	d       *db.DB
	machine string
}

const chatCols = `kind, session_id, slot_id, name, display_name, auto_title_at_rename, cwd,
	thread_id, shell_argv, launch, keep_awake, awake, last_pane_id, was_live, last_sleep,
	created_at, last_active_at`

func (b dbBackend) load(projectID string) ([]Entry, error) {
	rows, err := b.d.R.Query(`SELECT `+chatCols+` FROM chats WHERE machine=? AND project_id=? ORDER BY rowid`,
		b.machine, projectID)
	if err != nil {
		return nil, fmt.Errorf("sessions: load %s: %w", projectID, err)
	}
	defer rows.Close()
	var out []Entry
	for rows.Next() {
		e, err := scanEntry(rows, nil)
		if err != nil {
			return nil, fmt.Errorf("sessions: load %s: %w", projectID, err)
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// scanEntry reads one row of chatCols, preceded by the chat id when id is
// not nil.
func scanEntry(rows *sql.Rows, id *string) (Entry, error) {
	var e Entry
	var kind string
	var sid, slot, name, disp, cwd, thread, pane sql.NullString
	var autoTitle, argv, launch, sleep sql.NullString
	var awake sql.NullBool
	var created, active sql.NullInt64
	dst := []any{&kind, &sid, &slot, &name, &disp, &autoTitle, &cwd, &thread, &argv, &launch,
		&e.KeepAwake, &awake, &pane, &e.WasLive, &sleep, &created, &active}
	if id != nil {
		dst = append([]any{id}, dst...)
	}
	if err := rows.Scan(dst...); err != nil {
		return e, err
	}
	e.Kind = proto.PaneKind(kind)
	e.SessionID, e.SlotID, e.Name, e.DisplayName = sid.String, slot.String, name.String, disp.String
	e.Cwd, e.ThreadID, e.LastPaneID = cwd.String, thread.String, pane.String
	e.CreatedAt, e.LastActiveAt = db.FromMs(created.Int64), db.FromMs(active.Int64)
	if autoTitle.Valid {
		v := autoTitle.String
		e.AutoTitleAtRename = &v
	}
	if awake.Valid {
		v := awake.Bool
		e.Awake = &v
	}
	for _, f := range []struct {
		col sql.NullString
		dst any
	}{{argv, &e.ShellArgv}, {launch, &e.Launch}, {sleep, &e.LastSleep}} {
		if f.col.Valid && f.col.String != "" {
			if err := json.Unmarshal([]byte(f.col.String), f.dst); err != nil {
				return e, err
			}
		}
	}
	return e, nil
}

// save makes the project's rows equal to entries, in one transaction:
// entries that differ from their row are upserted by chat id, and rows no
// longer in the list are deleted. Only changed rows are written, since a
// Touch saves the whole list and a project can hold hundreds of chats.
// Order of first insertion is kept (rowid), like the file.
func (b dbBackend) save(projectID string, entries []Entry) error {
	tx, err := b.d.W.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := ensureProjectRow(tx, b.machine, projectID, time.Now()); err != nil {
		return err
	}
	current, err := currentRows(tx, b.machine, projectID)
	if err != nil {
		return err
	}
	keep := make(map[string]bool, len(entries))
	for _, e := range entries {
		id := ChatRowID(b.machine, projectID, e)
		keep[id] = true
		if old, ok := current[id]; ok && reflect.DeepEqual(old, atDBPrecision(e)) {
			continue
		}
		if err := upsertEntry(tx, id, b.machine, projectID, e); err != nil {
			return err
		}
	}
	for id := range current {
		if keep[id] {
			continue
		}
		if _, err := tx.Exec(`DELETE FROM chats WHERE id=?`, id); err != nil {
			return fmt.Errorf("sessions: save %s: %w", projectID, err)
		}
	}
	return tx.Commit()
}

func currentRows(tx *sql.Tx, machine, projectID string) (map[string]Entry, error) {
	rows, err := tx.Query(`SELECT id, `+chatCols+` FROM chats WHERE machine=? AND project_id=?`, machine, projectID)
	if err != nil {
		return nil, fmt.Errorf("sessions: save %s: %w", projectID, err)
	}
	defer rows.Close()
	out := map[string]Entry{}
	for rows.Next() {
		var id string
		e, err := scanEntry(rows, &id)
		if err != nil {
			return nil, fmt.Errorf("sessions: save %s: %w", projectID, err)
		}
		out[id] = e
	}
	return out, rows.Err()
}

// atDBPrecision is e as it reads back from the table: times in UTC
// milliseconds, an empty argv as none.
func atDBPrecision(e Entry) Entry {
	e.CreatedAt = db.FromMs(db.NowMs(e.CreatedAt))
	e.LastActiveAt = db.FromMs(db.NowMs(e.LastActiveAt))
	if len(e.ShellArgv) == 0 {
		e.ShellArgv = nil
	}
	return e
}

// ensureProjectRow gives chats a project to point at when the registry has
// none: the orchestrator's own project, or a project removed long ago. The
// row is born removed, so it never appears as a project; adding the id to
// the registry later brings it back with real values.
func ensureProjectRow(tx *sql.Tx, machine, projectID string, now time.Time) error {
	ms := db.NowMs(now)
	_, err := tx.Exec(`INSERT INTO projects(machine, id, name, cwd, sort, created_at, updated_at, removed_at)
		VALUES (?,?,?,'',-1,?,?,?) ON CONFLICT(machine, id) DO NOTHING`, machine, projectID, projectID, ms, ms, ms)
	if err != nil {
		return fmt.Errorf("sessions: project row %s: %w", projectID, err)
	}
	return nil
}

func jsonOrNull(v any, empty bool) (any, error) {
	if empty {
		return nil, nil
	}
	raw, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	return string(raw), nil
}

func nullable(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func upsertEntry(tx *sql.Tx, id, machine, projectID string, e Entry) error {
	argv, err := jsonOrNull(e.ShellArgv, len(e.ShellArgv) == 0)
	if err != nil {
		return err
	}
	launch, err := jsonOrNull(e.Launch, e.Launch == nil)
	if err != nil {
		return err
	}
	sleep, err := jsonOrNull(e.LastSleep, e.LastSleep == nil)
	if err != nil {
		return err
	}
	var autoTitle, awake any
	if e.AutoTitleAtRename != nil {
		autoTitle = *e.AutoTitleAtRename
	}
	if e.Awake != nil {
		awake = *e.Awake
	}
	_, err = tx.Exec(`INSERT INTO chats(id, machine, project_id, `+chatCols+`)
		VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)
		ON CONFLICT(id) DO UPDATE SET kind=excluded.kind, session_id=excluded.session_id,
		  slot_id=excluded.slot_id, name=excluded.name, display_name=excluded.display_name,
		  auto_title_at_rename=excluded.auto_title_at_rename, cwd=excluded.cwd,
		  thread_id=excluded.thread_id, shell_argv=excluded.shell_argv, launch=excluded.launch,
		  keep_awake=excluded.keep_awake, awake=excluded.awake, last_pane_id=excluded.last_pane_id,
		  was_live=excluded.was_live, last_sleep=excluded.last_sleep,
		  created_at=excluded.created_at, last_active_at=excluded.last_active_at`,
		id, machine, projectID, string(e.Kind), nullable(e.SessionID), nullable(e.SlotID), nullable(e.Name),
		nullable(e.DisplayName), autoTitle, nullable(e.Cwd), nullable(e.ThreadID), argv, launch,
		e.KeepAwake, awake, nullable(e.LastPaneID), e.WasLive, sleep,
		db.NowMs(e.CreatedAt), db.NowMs(e.LastActiveAt))
	if err != nil {
		return fmt.Errorf("sessions: save %s: %w", id, err)
	}
	return nil
}
