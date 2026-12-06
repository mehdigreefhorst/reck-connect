package sessions

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/rudie-verweij/reck-connect/daemon/internal/db"
)

// ImportReport says what ImportFiles did.
type ImportReport struct {
	Projects int      // files imported in this run
	Rows     int      // entries written in this run
	Skipped  []string // files left in place because they could not be read
}

// ImportFiles copies the JSON session index in dir (one <project>.json per
// project) into the chats table, once per file. Each file is its own
// transaction; after its commit the file is renamed to
// <file>.imported-YYYYMMDD and kept. A file already recorded in the import
// ledger is not read again, so a run that died halfway finishes the rest
// on the next start. A file that does not parse is skipped, left where it
// is, and reported. A missing dir is nothing to import.
func ImportFiles(d *db.DB, machine, dir string, now time.Time) (ImportReport, error) {
	var rep ImportReport
	var notRenamed []error
	paths, err := filepath.Glob(filepath.Join(dir, "*.json"))
	if err != nil {
		return rep, err
	}
	sort.Strings(paths)
	for _, path := range paths {
		done, err := d.Imported("sessions", path)
		if err != nil {
			return rep, err
		}
		if done {
			continue
		}
		projectID := strings.TrimSuffix(filepath.Base(path), ".json")
		entries, err := readIndexFile(path, projectID)
		if err != nil {
			rep.Skipped = append(rep.Skipped, path)
			continue
		}
		if err := importOne(d, machine, projectID, path, entries, now); err != nil {
			return rep, err
		}
		rep.Projects++
		rep.Rows += len(entries)
		if err := os.Rename(path, path+".imported-"+now.Format("20060102")); err != nil {
			notRenamed = append(notRenamed, fmt.Errorf("sessions import: %s: %w: %v", path, db.ErrImportedNotRenamed, err))
		}
	}
	return rep, errors.Join(notRenamed...)
}

// importOne writes a file's entries without replacing rows already there:
// a run that died after its commit and before the rename must not
// overwrite what the daemon wrote since.
func importOne(d *db.DB, machine, projectID, path string, entries []Entry, now time.Time) error {
	tx, err := d.W.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := ensureProjectRow(tx, machine, projectID, now); err != nil {
		return err
	}
	for _, e := range entries {
		id := ChatRowID(machine, projectID, e)
		var n int
		if err := tx.QueryRow(`SELECT count(*) FROM chats WHERE id=?`, id).Scan(&n); err != nil {
			return err
		}
		if n > 0 {
			continue
		}
		if err := upsertEntry(tx, id, machine, projectID, e); err != nil {
			return err
		}
	}
	if err := db.RecordImport(tx, "sessions", path, len(entries), now); err != nil {
		return err
	}
	return tx.Commit()
}
