package usage

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/rudie-verweij/reck-connect/daemon/internal/db"
)

// ImportFile copies the usage database in dir (usage.db) into reck.db as
// machine's usage, once: every table through ATTACH, its settings into
// reck.db's settings table, its install id kept; one transaction, recorded
// in the import ledger. Then usage.db is renamed
// usage.db.imported-YYYYMMDD. Rows reck.db holds already are kept. It
// returns the rows copied. Call it before the usage store is opened, with
// nothing else using usage.db.
func ImportFile(d *db.DB, machine, dir string, now time.Time) (int, error) {
	path := filepath.Join(dir, DBFilename)
	if _, err := os.Stat(path); errors.Is(err, os.ErrNotExist) {
		return 0, nil
	}
	done, err := d.Imported("usage", path)
	if err != nil {
		return 0, err
	}
	if done {
		if ImportedBefore(dir) {
			return 0, fmt.Errorf("usage import: %s: %w: it was imported before; a newer file is not read", path, db.ErrImportedNotRenamed)
		}
		// The daemon stopped between the commit and the rename.
		if err := foldWAL(path); err != nil {
			return 0, fmt.Errorf("usage import: %w: %v", db.ErrImportedNotRenamed, err)
		}
		return 0, renameImported(path, now)
	}
	if err := foldWAL(path); err != nil {
		return 0, fmt.Errorf("usage import: %w", err)
	}
	ctx := context.Background()
	conn, err := d.W.Conn(ctx) // ATTACH holds for this connection only
	if err != nil {
		return 0, err
	}
	defer conn.Close()
	if _, err := conn.ExecContext(ctx, schemaDDL); err != nil {
		return 0, fmt.Errorf("usage import: %w", err)
	}
	if _, err := conn.ExecContext(ctx, `ATTACH DATABASE ? AS old`, "file:"+path+"?mode=ro"); err != nil {
		return 0, fmt.Errorf("usage import: attach: %w", err)
	}
	n, err := copyAttached(ctx, conn, machine, path, now)
	if _, derr := conn.ExecContext(ctx, `DETACH DATABASE old`); err == nil && derr != nil {
		// The rows are in; only this connection still holds the file.
		return n, fmt.Errorf("usage import: detach: %w: %v", db.ErrImportedNotRenamed, derr)
	}
	if err != nil {
		return 0, fmt.Errorf("usage import: %w", err)
	}
	return n, renameImported(path, now)
}

// ImportedBefore reports whether dir's usage.db was moved into reck.db.
func ImportedBefore(dir string) bool {
	m, _ := filepath.Glob(filepath.Join(dir, DBFilename+".imported-*"))
	return len(m) > 0
}

// foldWAL writes the database's -wal into the file itself and removes the
// -wal and -shm, so usage.db is one file to copy, rename and roll back.
func foldWAL(path string) error {
	old, err := sql.Open("sqlite", path)
	if err != nil {
		return err
	}
	defer old.Close()
	old.SetMaxOpenConns(1)
	var mode string
	if err := old.QueryRow(`PRAGMA journal_mode = DELETE`).Scan(&mode); err != nil {
		return fmt.Errorf("%s: fold its write-ahead log: %w", path, err)
	}
	if mode != "delete" {
		return fmt.Errorf("%s: fold its write-ahead log: journal mode is still %q", path, mode)
	}
	return old.Close()
}

func renameImported(path string, now time.Time) error {
	if err := os.Rename(path, path+".imported-"+now.Format("20060102")); err != nil {
		return fmt.Errorf("usage import: %s: %w: %v", path, db.ErrImportedNotRenamed, err)
	}
	return nil
}

func copyAttached(ctx context.Context, conn *sql.Conn, machine, path string, now time.Time) (int, error) {
	tables, err := oldTables(ctx, conn)
	if err != nil {
		return 0, err
	}
	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	total := 0
	for _, t := range tables {
		var q string
		switch t {
		case "settings":
			q = `INSERT INTO main.settings(scope, key, value, updated_at)
				SELECT ?, '` + reckSettingPrefix + `' || key, json_quote(value), updated_at * 1000 FROM old.settings WHERE true
				ON CONFLICT(scope, key) DO NOTHING`
		default:
			cols, err := oldColumns(ctx, tx, t)
			if err != nil {
				return 0, err
			}
			list := strings.Join(cols, ", ")
			// What reck.db holds already (its install id too) stays.
			q = `INSERT INTO main.` + t + `(` + list + `) SELECT ` + list + ` FROM old.` + t + ` WHERE true ON CONFLICT DO NOTHING`
		}
		var res sql.Result
		if t == "settings" {
			res, err = tx.ExecContext(ctx, q, machine)
		} else {
			res, err = tx.ExecContext(ctx, q)
		}
		if err != nil {
			return 0, fmt.Errorf("%s: %w", t, err)
		}
		n, _ := res.RowsAffected()
		total += int(n)
	}
	if err := db.RecordImport(tx, "usage", path, total, now); err != nil {
		return 0, err
	}
	return total, tx.Commit()
}

// importTables are the tables of usage.db that move.
var importTables = map[string]bool{"schema_meta": true, "context_samples": true, "quota_samples": true,
	"turn_usage": true, "agent_sessions": true, "plan_samples": true, "settings": true}

// oldTables are the attached database's tables that move.
func oldTables(ctx context.Context, conn *sql.Conn) ([]string, error) {
	rows, err := conn.QueryContext(ctx, `SELECT name FROM old.sqlite_master WHERE type = 'table' AND name NOT LIKE 'sqlite_%' ORDER BY name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			return nil, err
		}
		if importTables[n] {
			out = append(out, n)
		}
	}
	return out, rows.Err()
}

func oldColumns(ctx context.Context, tx *sql.Tx, table string) ([]string, error) {
	rows, err := tx.QueryContext(ctx, `SELECT name FROM pragma_table_info(?, 'old')`, table)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			return nil, err
		}
		// A sample's id only orders its own table; reck.db gives it a new
		// one, so it can never clash with a row recorded there.
		if n == "id" && table != "schema_meta" {
			continue
		}
		out = append(out, `"`+n+`"`)
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("%s: no columns", table)
	}
	return out, rows.Err()
}
