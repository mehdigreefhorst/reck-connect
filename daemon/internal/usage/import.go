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
// machine's usage, once: every table through ATTACH (rows still in its WAL
// included), its settings into reck.db's settings table, its install id
// kept; one transaction, recorded in the import ledger. Then usage.db and
// its -wal and -shm are renamed <name>.imported-YYYYMMDD. It returns the
// rows copied. Call it before the usage store is opened.
func ImportFile(d *db.DB, machine, dir string, now time.Time) (int, error) {
	path := filepath.Join(dir, DBFilename)
	if _, err := os.Stat(path); errors.Is(err, os.ErrNotExist) {
		return 0, nil
	}
	done, err := d.Imported("usage", path)
	if err != nil || done {
		return 0, err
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
	defer conn.ExecContext(ctx, `DETACH DATABASE old`)
	n, err := copyAttached(ctx, conn, machine, path, now)
	if err != nil {
		return 0, fmt.Errorf("usage import: %w", err)
	}
	if _, err := conn.ExecContext(ctx, `DETACH DATABASE old`); err != nil {
		return n, fmt.Errorf("usage import: detach: %w", err)
	}
	var notRenamed []error
	for _, p := range []string{path, path + "-wal", path + "-shm"} {
		if _, err := os.Stat(p); err != nil {
			continue
		}
		if err := os.Rename(p, p+".imported-"+now.Format("20060102")); err != nil {
			notRenamed = append(notRenamed, fmt.Errorf("usage import: %s: %w: %v", p, db.ErrImportedNotRenamed, err))
		}
	}
	return n, errors.Join(notRenamed...)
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
			verb := "INSERT"
			if t == "schema_meta" {
				verb = "INSERT OR REPLACE"
			}
			q = verb + ` INTO main.` + t + `(` + list + `) SELECT ` + list + ` FROM old.` + t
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

// oldTables are the attached database's tables that reck.db holds too.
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
		out = append(out, n)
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
		out = append(out, `"`+n+`"`)
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("%s: no columns", table)
	}
	return out, rows.Err()
}
