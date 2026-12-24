// Package settingsdb is the one seam of Reck's settings stores: a Blob
// loads and saves one JSON document, from a file (the Mac) or a row of
// reck.db's settings table (the station).
package settingsdb

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"time"

	"github.com/rudie-verweij/reck-connect/daemon/internal/db"
)

// Blob is where one settings document is kept.
type Blob interface {
	// Load returns the stored document; an error wrapping os.ErrNotExist
	// when there is none.
	Load() ([]byte, error)
	// Save stores raw durably, or nothing of it.
	Save(raw []byte) error
	// String names it for logs.
	String() string
}

// File is the document in a file, written atomically and durably.
func File(path string) Blob { return fileBlob(path) }

type fileBlob string

func (f fileBlob) String() string { return string(f) }

func (f fileBlob) Load() ([]byte, error) { return os.ReadFile(string(f)) }

func (f fileBlob) Save(raw []byte) error {
	path := string(f)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+"-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(raw); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Chmod(tmp.Name(), 0o600); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

// Row is the document in reck.db's settings table, under (machine, key).
func Row(d *db.DB, machine, key string) Blob { return rowBlob{d, machine, key} }

type rowBlob struct {
	d            *db.DB
	machine, key string
}

func (r rowBlob) String() string { return "reck.db settings " + r.machine + "/" + r.key }

func (r rowBlob) Load() ([]byte, error) {
	var v string
	err := r.d.R.QueryRow(`SELECT value FROM settings WHERE scope = ? AND key = ?`, r.machine, r.key).Scan(&v)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("settings %s: %w", r.key, os.ErrNotExist)
	}
	if err != nil {
		return nil, err
	}
	return []byte(v), nil
}

func (r rowBlob) Save(raw []byte) error {
	_, err := r.d.W.Exec(`INSERT INTO settings(scope, key, value, updated_at) VALUES (?,?,?,?)
		ON CONFLICT(scope, key) DO UPDATE SET value = excluded.value, updated_at = excluded.updated_at`,
		r.machine, r.key, string(raw), db.NowMs(time.Now()))
	return err
}

// ImportFile copies the settings file at path into reck.db under (machine,
// key), once, then renames it <name>.imported-YYYYMMDD. It reports whether
// it imported. A file that is missing, or is not JSON, is left in place
// and not imported (the store then uses its defaults, as before).
func ImportFile(d *db.DB, machine, key, path string, now time.Time) (bool, error) {
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("settings import %s: %w", path, err)
	}
	if !json.Valid(raw) {
		slog.Warn("settings: file is not valid JSON; left in place, not imported", "file", path)
		return false, nil
	}
	done, err := d.Imported("settings", path)
	if err != nil {
		return false, err
	}
	if done {
		slog.Warn("settings: file was imported before and is no longer read; reck.db's settings are used", "file", path)
		return false, nil
	}
	tx, err := d.W.Begin()
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	// Settings saved in reck.db are the newer ones: a file beside them was
	// written by a start without reck.db, from defaults.
	res, err := tx.Exec(`INSERT INTO settings(scope, key, value, updated_at) VALUES (?,?,?,?)
		ON CONFLICT(scope, key) DO NOTHING`, machine, key, string(raw), db.NowMs(now))
	if err != nil {
		return false, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		slog.Warn("settings: reck.db already has these settings; the file's are not used", "file", path, "key", key)
	}
	if err := db.RecordImport(tx, "settings", path, 1, now); err != nil {
		return false, err
	}
	if err := tx.Commit(); err != nil {
		return false, err
	}
	if err := os.Rename(path, path+".imported-"+now.Format("20060102")); err != nil {
		return true, fmt.Errorf("settings import %s: %w: %v", path, db.ErrImportedNotRenamed, err)
	}
	return true, nil
}
