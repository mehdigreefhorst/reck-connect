package inbox

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/rudie-verweij/reck-connect/daemon/internal/db"
)

// ImportFiles copies the file store in dir (state.json, log.jsonl) into
// reck.db as machine's inbox, once: one transaction, recorded in the
// import ledger, then both files are renamed <name>.imported-YYYYMMDD and
// kept. It returns 1 when it imported, 0 when there was nothing to import
// (no state.json) or it was imported before. A state.json that does not
// parse is an error: nothing is imported and the files stay.
func ImportFiles(d *db.DB, machine, dir string, now time.Time) (int, error) {
	statePath := filepath.Join(dir, "state.json")
	logPath := filepath.Join(dir, "log.jsonl")
	if _, err := os.Stat(statePath); errors.Is(err, os.ErrNotExist) {
		return 0, nil
	}
	done, err := d.Imported("inbox", statePath)
	if err != nil || done {
		return 0, err
	}
	fb := &fileBackend{dir: dir}
	st, err := fb.loadState()
	if err != nil {
		return 0, fmt.Errorf("inbox import: %w", err)
	}
	var msgs []Message
	if f, err := os.Open(logPath); err == nil {
		msgs, err = readLog(f)
		f.Close()
		if err != nil {
			return 0, fmt.Errorf("inbox import: %w", err)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return 0, fmt.Errorf("inbox import: %w", err)
	}
	tx, err := d.W.Begin()
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	if err := saveStateTx(tx, machine, withMaps(st)); err != nil {
		return 0, fmt.Errorf("inbox import: %w", err)
	}
	for _, m := range msgs {
		if err := insertMessage(tx, machine, m); err != nil {
			return 0, fmt.Errorf("inbox import: %w", err)
		}
	}
	if err := db.RecordImport(tx, "inbox", statePath, len(msgs), now); err != nil {
		return 0, err
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	var notRenamed []error
	for _, p := range []string{statePath, logPath} {
		if _, err := os.Stat(p); err != nil {
			continue
		}
		if err := os.Rename(p, p+".imported-"+now.Format("20060102")); err != nil {
			notRenamed = append(notRenamed, fmt.Errorf("inbox import: %s: %w: %v", p, db.ErrImportedNotRenamed, err))
		}
	}
	return 1, errors.Join(notRenamed...)
}
