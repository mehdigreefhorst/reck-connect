package orchestrator

import (
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"time"

	"github.com/rudie-verweij/reck-connect/daemon/internal/db"
)

// stateStore keeps the list of orchestrators and each one's placed chats.
// Tokens stay files in the state folder whichever store is used.
type stateStore interface {
	loadList() ([]entry, error)
	saveList(entries []entry) error
	newView(id string) (*View, error)
	forgetView(id string) error
}

// pickStateStore is reck.db when the daemon has one (after importing the
// files once), else the files. A failed import keeps the files, untouched.
func pickStateStore(cfg Config, state string) stateStore {
	if cfg.DB == nil {
		return fileState{dir: state}
	}
	n, err := ImportState(cfg.DB, cfg.Machine, state, time.Now())
	if errors.Is(err, db.ErrImportedNotRenamed) {
		slog.Warn("orchestrator: list imported into reck.db but not renamed; it is no longer read", "err", err)
		err = nil
	}
	if err != nil {
		slog.Error("orchestrator: importing the list into reck.db failed; keeping the files", "err", err)
		return fileState{dir: state}
	}
	if n > 0 {
		slog.Info("orchestrator: imported the list into reck.db", "orchestrators", n)
	}
	return dbState{d: cfg.DB, machine: cfg.Machine}
}

// fileState: orchestrators.json and view*.json in the state folder.
type fileState struct{ dir string }

func (f fileState) loadList() ([]entry, error)     { return loadRegistry(f.dir) }
func (f fileState) saveList(entries []entry) error { return saveRegistry(f.dir, entries) }
func (f fileState) newView(id string) (*View, error) {
	return NewView(filepath.Join(f.dir, viewFileName(id)))
}

func (f fileState) forgetView(id string) error {
	err := os.Remove(filepath.Join(f.dir, viewFileName(id)))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}
