package orchestrator

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/rudie-verweij/reck-connect/daemon/internal/db"
)

// ImportState copies orchestrators.json and each orchestrator's view file
// from the state folder into reck.db, once: one transaction, recorded in
// the import ledger, then the files are renamed <name>.imported-YYYYMMDD
// and kept. It returns how many orchestrators it imported (0 when there
// is no list file or it was imported before). A damaged list is an error
// and nothing is imported: the files stay the truth until it is fixed.
func ImportState(d *db.DB, machine, stateDir string, now time.Time) (int, error) {
	listPath := filepath.Join(stateDir, registryFile)
	if _, err := os.Stat(listPath); errors.Is(err, os.ErrNotExist) {
		return 0, nil
	}
	done, err := d.Imported("orchestrators", listPath)
	if err != nil || done {
		return 0, err
	}
	entries, err := loadRegistry(stateDir)
	if err != nil {
		return 0, fmt.Errorf("orchestrator import: %w", err)
	}
	tx, err := d.W.Begin()
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	if err := saveListTx(tx, machine, entries, now); err != nil {
		return 0, err
	}
	var views []string
	for _, e := range entries {
		path := filepath.Join(stateDir, viewFileName(e.ID))
		if _, err := os.Stat(path); err != nil {
			continue
		}
		v, err := NewView(path)
		if err != nil {
			return 0, fmt.Errorf("orchestrator import: %s: %w", path, err)
		}
		if err := savePlacedTx(tx, machine, e.ID, v.Placed(), now); err != nil {
			return 0, err
		}
		if err := db.RecordImport(tx, "orchestrator-views", path, len(v.Placed()), now); err != nil {
			return 0, err
		}
		views = append(views, path)
	}
	if err := db.RecordImport(tx, "orchestrators", listPath, len(entries), now); err != nil {
		return 0, err
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	var notRenamed []error
	for _, p := range append([]string{listPath}, views...) {
		if err := os.Rename(p, p+".imported-"+now.Format("20060102")); err != nil {
			notRenamed = append(notRenamed, fmt.Errorf("orchestrator import: %s: %w: %v", p, db.ErrImportedNotRenamed, err))
		}
	}
	return len(entries), errors.Join(notRenamed...)
}
