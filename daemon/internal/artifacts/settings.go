package artifacts

import (
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"sync"
)

const (
	// DefaultMaxPerChat is how many artifacts a chat keeps with no
	// settings file.
	DefaultMaxPerChat = 20
	// MinMaxPerChat and MaxMaxPerChat bound the setting.
	MinMaxPerChat = 1
	MaxMaxPerChat = 100
	// DefaultMaxPerOrchestrator is how many artifacts an orchestrator's
	// strip shows: it collects those of every chat in its view.
	DefaultMaxPerOrchestrator = 50
	// MinMaxPerOrchestrator and MaxMaxPerOrchestrator bound that setting.
	MinMaxPerOrchestrator = 1
	MaxMaxPerOrchestrator = 200
)

// ErrInvalidSettings marks a settings value outside its range.
var ErrInvalidSettings = errors.New("artifacts: invalid settings")

// Settings are the artifact strip's limits, editable in the app.
type Settings struct {
	// MaxPerChat: a chat keeps this many artifacts; the oldest drops off.
	MaxPerChat int `json:"max_per_chat"`
	// MaxPerOrchestrator: an orchestrator's strip shows this many of the
	// artifacts of the chats in its view, newest first. The app applies
	// it; the home daemon keeps it.
	MaxPerOrchestrator int `json:"max_per_orchestrator"`
}

func DefaultSettings() Settings {
	return Settings{MaxPerChat: DefaultMaxPerChat, MaxPerOrchestrator: DefaultMaxPerOrchestrator}
}

func (s Settings) Validate() error {
	if s.MaxPerChat < MinMaxPerChat || s.MaxPerChat > MaxMaxPerChat {
		return fmt.Errorf("max_per_chat must be %d to %d", MinMaxPerChat, MaxMaxPerChat)
	}
	if s.MaxPerOrchestrator < MinMaxPerOrchestrator || s.MaxPerOrchestrator > MaxMaxPerOrchestrator {
		return fmt.Errorf("max_per_orchestrator must be %d to %d", MinMaxPerOrchestrator, MaxMaxPerOrchestrator)
	}
	return nil
}

// SettingsStore holds the settings and their file.
type SettingsStore struct {
	path string
	mu   sync.Mutex
	cur  Settings
}

// NewSettingsStore loads path. A missing file gives the defaults; an
// unreadable or invalid one gives the defaults and is logged.
func NewSettingsStore(path string) *SettingsStore {
	st := &SettingsStore{path: path, cur: DefaultSettings()}
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return st
	}
	// Starting from the defaults, a file from before a field existed
	// keeps that field's default.
	s := DefaultSettings()
	if err == nil {
		err = json.Unmarshal(raw, &s)
	}
	if err == nil {
		err = s.Validate()
	}
	if err != nil {
		slog.Warn("artifacts: settings unreadable, using defaults", "path", path, "err", err)
		return st
	}
	st.cur = s
	return st
}

func (st *SettingsStore) Get() Settings {
	st.mu.Lock()
	defer st.mu.Unlock()
	return st.cur
}

// Set validates, stores and adopts new settings.
func (st *SettingsStore) Set(s Settings) error {
	st.mu.Lock()
	defer st.mu.Unlock()
	return st.setLocked(s)
}

// Update applies change to the current settings and stores the result,
// under one lock, so two partial updates at once cannot undo each other.
// It returns the settings now in force.
func (st *SettingsStore) Update(change func(Settings) Settings) (Settings, error) {
	st.mu.Lock()
	defer st.mu.Unlock()
	if err := st.setLocked(change(st.cur)); err != nil {
		return st.cur, err
	}
	return st.cur, nil
}

func (st *SettingsStore) setLocked(s Settings) error {
	if err := s.Validate(); err != nil {
		return fmt.Errorf("%w: %w", ErrInvalidSettings, err)
	}
	raw, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(st.path), 0o700); err != nil {
		return err
	}
	tmp := st.path + ".tmp"
	if err := writeSynced(tmp, raw); err != nil {
		return err
	}
	if err := os.Rename(tmp, st.path); err != nil {
		return err
	}
	st.cur = s
	return nil
}

// writeSynced writes raw to file and flushes it to disk, so a rename over
// the real name cannot expose an empty file after a crash.
func writeSynced(file string, raw []byte) error {
	f, err := os.OpenFile(file, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	if _, err := f.Write(raw); err != nil {
		f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}
