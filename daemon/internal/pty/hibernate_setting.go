package pty

import (
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"time"

	"github.com/rudie-verweij/reck-connect/proto"
)

// ErrHibernationUnavailable is returned when the setting is switched on
// while the daemon runs with --hibernate-after=0.
var ErrHibernationUnavailable = errors.New("hibernation is disabled by --hibernate-after=0")

type hibernationFile struct {
	Enabled bool `json:"enabled"`
}

// loadHibernationEnabled reads the persisted choice. A missing or
// unreadable file means off: hibernation is opt-in.
func loadHibernationEnabled(path string) bool {
	b, err := os.ReadFile(path)
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			slog.Warn("hibernation: settings unreadable; staying off", "path", path, "err", err)
		}
		return false
	}
	var f hibernationFile
	if err := json.Unmarshal(b, &f); err != nil {
		slog.Warn("hibernation: settings malformed; staying off", "path", path, "err", err)
		return false
	}
	return f.Enabled
}

func saveHibernationEnabled(path string, enabled bool) error {
	b, err := json.Marshal(hibernationFile{Enabled: enabled})
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// hibernateWindow is the idle time after which a Claude pane is
// hibernated, or 0 when hibernation (and lazy restore) is off.
func (m *Manager) hibernateWindow() time.Duration {
	if m.hibernateAfter <= 0 || m.hibernateOff.Load() {
		return 0
	}
	return m.hibernateAfter
}

// HibernationSettings reports the station's hibernation setting.
func (m *Manager) HibernationSettings() proto.HibernationSettings {
	return proto.HibernationSettings{
		Enabled:      m.hibernateWindow() > 0,
		Available:    m.hibernateAfter > 0,
		AfterSeconds: int(m.hibernateAfter / time.Second),
	}
}

// SetHibernationEnabled switches hibernation on or off and persists the
// choice. It takes effect at the next idle check; panes that are already
// asleep stay asleep until used.
func (m *Manager) SetHibernationEnabled(enabled bool) (proto.HibernationSettings, error) {
	if enabled && m.hibernateAfter <= 0 {
		return m.HibernationSettings(), ErrHibernationUnavailable
	}
	if m.hibernateSettingsPath != "" {
		if err := saveHibernationEnabled(m.hibernateSettingsPath, enabled); err != nil {
			return m.HibernationSettings(), err
		}
	}
	m.hibernateOff.Store(!enabled)
	slog.Info("hibernation setting changed", "enabled", enabled)
	return m.HibernationSettings(), nil
}
