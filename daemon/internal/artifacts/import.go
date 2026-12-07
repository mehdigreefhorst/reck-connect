package artifacts

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/rudie-verweij/reck-connect/daemon/internal/db"
	"github.com/rudie-verweij/reck-connect/proto"
)

// ImportReport says what ImportFiles did.
type ImportReport struct {
	Files   int      // files imported in this run
	Rows    int      // chips written in this run
	Skipped []string // files left in place because they could not be read
}

// ImportFiles copies the file store under dir (<project>/<session>.json)
// into reck.db, once per file: one transaction each, recorded in the
// import ledger, then the file is renamed <file>.imported-YYYYMMDD and
// kept. Each chip is recorded with the store's own rules at its own time,
// so an import never undoes a newer row. A file that does not parse is
// left in place and reported. A missing dir is nothing to import.
func ImportFiles(d *db.DB, machine, dir string, now time.Time) (ImportReport, error) {
	var rep ImportReport
	var notRenamed []error
	paths, err := filepath.Glob(filepath.Join(dir, "*", "*.json"))
	if err != nil {
		return rep, err
	}
	sort.Strings(paths)
	for _, path := range paths {
		if strings.HasPrefix(filepath.Base(path), ".") {
			continue
		}
		done, err := d.Imported("artifacts", path)
		if err != nil {
			return rep, err
		}
		if done {
			continue
		}
		var list []proto.PaneArtifact
		raw, err := os.ReadFile(path)
		if err == nil {
			err = json.Unmarshal(raw, &list)
		}
		if err != nil {
			rep.Skipped = append(rep.Skipped, path)
			continue
		}
		project := filepath.Base(filepath.Dir(path))
		session := strings.TrimSuffix(filepath.Base(path), ".json")
		if err := importOne(d, ChatID(machine, project, session), path, list, now); err != nil {
			return rep, err
		}
		rep.Files++
		rep.Rows += len(list)
		if err := os.Rename(path, path+".imported-"+now.Format("20060102")); err != nil {
			notRenamed = append(notRenamed, fmt.Errorf("artifacts import: %s: %w: %v", path, db.ErrImportedNotRenamed, err))
		}
	}
	return rep, errors.Join(notRenamed...)
}

func importOne(d *db.DB, chat, path string, list []proto.PaneArtifact, now time.Time) error {
	tx, err := d.W.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	// Oldest first, so equal times end with the file's own order on top.
	for i := len(list) - 1; i >= 0; i-- {
		a := list[i]
		u, ok := NormalizeURL(a.URL)
		if !ok {
			continue
		}
		a.URL = u
		if err := upsertTx(tx, chat, a, a.UpdatedAt); err != nil {
			return err
		}
	}
	if err := db.RecordImport(tx, "artifacts", path, len(list), now); err != nil {
		return err
	}
	return tx.Commit()
}
