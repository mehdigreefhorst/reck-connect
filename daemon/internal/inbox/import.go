package inbox

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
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
	if err != nil {
		return 0, err
	}
	if done {
		// A crash after the commit left the files under their names.
		return 0, renameImported(now, statePath, logPath)
	}
	// Marked before the commit: a degraded start must not take these
	// files for the live inbox once reck.db may hold it.
	if err := os.WriteFile(filepath.Join(dir, movedMarker), []byte("the inbox lives in reck.db\n"), 0o600); err != nil {
		return 0, fmt.Errorf("inbox import: %w", err)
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
		if !validMessageID(m.ID) {
			continue // a hand-edited line: one bad line must not stop reck.db
		}
		if err := insertMessage(tx, machine, m, "ON CONFLICT DO NOTHING"); err != nil {
			return 0, fmt.Errorf("inbox import: %w", err)
		}
	}
	if err := db.RecordImport(tx, "inbox", statePath, len(msgs), now); err != nil {
		return 0, err
	}
	if err := tx.Commit(); err != nil {
		_ = os.Remove(filepath.Join(dir, movedMarker))
		return 0, err
	}
	return 1, renameImported(now, statePath, logPath)
}

// movedMarker, in the inbox folder, says its files were imported.
const movedMarker = "MOVED-TO-RECK-DB"

// MovedToDB reports whether the inbox in dir was moved into reck.db.
func MovedToDB(dir string) bool {
	_, err := os.Stat(filepath.Join(dir, movedMarker))
	return err == nil
}

func validMessageID(id string) bool {
	n, err := strconv.Atoi(strings.TrimPrefix(id, "inb-"))
	return err == nil && n > 0 && strings.HasPrefix(id, "inb-")
}

// renameImported renames each imported file that is still there.
func renameImported(now time.Time, paths ...string) error {
	var notRenamed []error
	for _, p := range paths {
		if _, err := os.Stat(p); err != nil {
			continue
		}
		if err := os.Rename(p, p+".imported-"+now.Format("20060102")); err != nil {
			notRenamed = append(notRenamed, fmt.Errorf("inbox import: %s: %w: %v", p, db.ErrImportedNotRenamed, err))
		}
	}
	return errors.Join(notRenamed...)
}
