// Package db owns reck.db, the station's one SQLite database: opening it,
// upgrading it with numbered migrations (a backup copy first), and the
// ledger of one-time imports from the old JSON and TOML files.
//
// It imports nothing internal. The packages that own each kind of record
// (config for projects, sessions for chats, …) keep their own table code
// and use DB's two handles: W for writes, R for reads.
package db

import (
	"database/sql"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	_ "modernc.org/sqlite"
)

//go:embed migrations/*.sql
var embedded embed.FS

// DB is an open reck.db. W is the only writer (one connection, so SQLite
// never answers "database is locked" between our own writers); R is a
// read-only pool that cannot write even by mistake.
type DB struct {
	W    *sql.DB
	R    *sql.DB
	Path string
}

// Options tune Open. The zero value is what the daemon uses.
type Options struct {
	// Migrations is the set of NNNN_name.sql files to apply. nil means
	// the embedded set; tests pass their own.
	Migrations fs.FS
	// Now stamps applied_at and names the backup. nil means time.Now.
	Now func() time.Time
}

const pragmas = "_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=foreign_keys(on)"

// Open opens (creating if needed) the database at path and brings it to
// the newest migration. When a step is pending on a database that already
// has one, the file is first copied to <path>.bak-<version>-<unix>; if that
// copy cannot be written nothing is applied. Each step runs in its own
// transaction, so a failing step leaves the database at the step before.
func Open(path string, opts Options) (*DB, error) {
	if opts.Migrations == nil {
		sub, err := fs.Sub(embedded, "migrations")
		if err != nil {
			return nil, err
		}
		opts.Migrations = sub
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, fmt.Errorf("db: mkdir: %w", err)
	}
	w, err := sql.Open("sqlite", "file:"+path+"?"+pragmas)
	if err != nil {
		return nil, fmt.Errorf("db: open %s: %w", path, err)
	}
	w.SetMaxOpenConns(1)
	if err := migrate(w, path, opts); err != nil {
		_ = w.Close()
		return nil, err
	}
	r, err := sql.Open("sqlite", "file:"+path+"?mode=ro&_pragma=query_only(1)&_pragma=busy_timeout(5000)&_pragma=foreign_keys(on)")
	if err != nil {
		_ = w.Close()
		return nil, fmt.Errorf("db: open read handle: %w", err)
	}
	if err := r.Ping(); err != nil {
		_ = w.Close()
		_ = r.Close()
		return nil, fmt.Errorf("db: read handle: %w", err)
	}
	return &DB{W: w, R: r, Path: path}, nil
}

// Close closes both handles.
func (d *DB) Close() error {
	return errors.Join(d.R.Close(), d.W.Close())
}

// Version is the newest applied migration, 0 for none.
func (d *DB) Version() (int, error) {
	return currentVersion(d.W)
}

// NowMs is t as UTC unix milliseconds, the unit of every time column.
// The zero time is 0.
func NowMs(t time.Time) int64 {
	if t.IsZero() {
		return 0
	}
	return t.UnixMilli()
}

// FromMs reverses NowMs: 0 is the zero time, anything else a UTC time.
func FromMs(ms int64) time.Time {
	if ms == 0 {
		return time.Time{}
	}
	return time.UnixMilli(ms).UTC()
}
