package orchestrator

import (
	"errors"
	"log/slog"
	"path/filepath"
	"time"

	"github.com/rudie-verweij/reck-connect/daemon/internal/db"
	"github.com/rudie-verweij/reck-connect/daemon/internal/settingsdb"
)

// settingsKey is the orchestrators' settings row in reck.db.
const settingsKey = "orchestrator-settings"

// pickSettingsBlob keeps the settings in reck.db when the daemon has it
// (importing settings.json once), else in the folder's settings.json.
func pickSettingsBlob(cfg Config, folder string) settingsdb.Blob {
	file := filepath.Join(folder, settingsFile)
	if cfg.DB == nil {
		return settingsdb.File(file)
	}
	if _, err := settingsdb.ImportFile(cfg.DB, cfg.Machine, settingsKey, file, time.Now()); err != nil {
		if !errors.Is(err, db.ErrImportedNotRenamed) {
			slog.Warn("orchestrator: settings import failed; using the file", "err", err)
			return settingsdb.File(file)
		}
		slog.Warn("orchestrator: settings imported but not renamed; the file is no longer read", "err", err)
	}
	return settingsdb.Row(cfg.DB, cfg.Machine, settingsKey)
}
