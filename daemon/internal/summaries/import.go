package summaries

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/rudie-verweij/reck-connect/daemon/internal/db"
)

// ImportReport says what ImportFiles did.
type ImportReport struct {
	Files, Rows int
	Skipped     []string // files that could not be read, left in place
}

// ImportFiles copies every <dir>/<project>/<session>.jsonl into reck.db as
// machine's summaries, once per file: each file in one transaction,
// recorded in the import ledger, then renamed <name>.imported-YYYYMMDD.
// Unparseable lines are skipped, as the file store skips them.
func ImportFiles(d *db.DB, machine, dir string, now time.Time) (ImportReport, error) {
	var rep ImportReport
	projects, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return rep, nil
	}
	if err != nil {
		return rep, fmt.Errorf("summaries import: %w", err)
	}
	var notRenamed []error
	for _, p := range projects {
		if !p.IsDir() || validID(p.Name()) != nil {
			continue
		}
		files, err := os.ReadDir(filepath.Join(dir, p.Name()))
		if err != nil {
			rep.Skipped = append(rep.Skipped, filepath.Join(dir, p.Name()))
			continue
		}
		for _, f := range files {
			name := f.Name()
			if f.IsDir() || !strings.HasSuffix(name, ".jsonl") {
				continue
			}
			path := filepath.Join(dir, p.Name(), name)
			n, err := importFile(d, machine, p.Name(), strings.TrimSuffix(name, ".jsonl"), path, now)
			switch {
			case errors.Is(err, errSkip):
				rep.Skipped = append(rep.Skipped, path)
				continue
			case err != nil:
				return rep, err
			case n < 0:
				continue // imported before
			}
			rep.Files++
			rep.Rows += n
			if err := os.Rename(path, path+".imported-"+now.Format("20060102")); err != nil {
				notRenamed = append(notRenamed, fmt.Errorf("summaries import: %s: %w: %v", path, db.ErrImportedNotRenamed, err))
			}
		}
	}
	return rep, errors.Join(notRenamed...)
}

var errSkip = errors.New("unreadable")

// importFile imports one file; -1 when it was imported before.
func importFile(d *db.DB, machine, projectID, sessionID, path string, now time.Time) (int, error) {
	if validID(sessionID) != nil {
		return 0, errSkip
	}
	done, err := d.Imported("summaries", path)
	if err != nil {
		return 0, err
	}
	if done {
		return -1, nil
	}
	entries, err := readLocked(path)
	if err != nil {
		return 0, errSkip
	}
	tx, err := d.W.Begin()
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	for _, e := range entries {
		if err := insertEntry(tx, machine, projectID, sessionID, e); err != nil {
			return 0, err
		}
	}
	if err := db.RecordImport(tx, "summaries", path, len(entries), now); err != nil {
		return 0, err
	}
	return len(entries), tx.Commit()
}
