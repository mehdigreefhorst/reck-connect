package summaries

// Settings for summaries and reports, editable in the app's Orchestrator
// settings. Stored on the daemon; the scheduler reads them on every tick,
// so a change applies without a restart.

import (
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/rudie-verweij/reck-connect/daemon/internal/settingsdb"
)

// Settings are the summaries and reports limits.
type Settings struct {
	// Enabled: write summaries on their own (settle, and for reports).
	// Off, reports quote the last reply; Summarise now still works.
	Enabled bool `json:"enabled"`
	// ReportQuietSeconds: an orchestrator turn is reported after this
	// much quiet.
	ReportQuietSeconds int `json:"report_quiet_seconds"`
	// SettleQuietMinutes: a chat with real work is summarised after this
	// much quiet.
	SettleQuietMinutes int `json:"settle_quiet_minutes"`
	// SettleCapMinutes: at most one settle summary per chat per this.
	SettleCapMinutes int `json:"settle_cap_minutes"`
	// Real work since the last summary: this many tool calls, any file
	// edit (when RealFileEdit), or this many reply characters.
	RealToolCalls  int  `json:"real_tool_calls"`
	RealFileEdit   bool `json:"real_file_edit"`
	RealReplyChars int  `json:"real_reply_chars"`
	// ForkTimeoutSeconds bounds one fork.
	ForkTimeoutSeconds int `json:"fork_timeout_seconds"`
	// MaxForks: forks running at once across the daemon.
	MaxForks int `json:"max_forks"`
	// SummaryWords: the most words a summary is asked to have.
	SummaryWords int `json:"summary_words"`
}

// DefaultSettings are the settings with no settings file.
func DefaultSettings() Settings {
	return Settings{
		Enabled:            true,
		ReportQuietSeconds: int(ReportQuiet / time.Second),
		SettleQuietMinutes: int(SettleQuiet / time.Minute),
		SettleCapMinutes:   int(SettleCap / time.Minute),
		RealToolCalls:      realToolCalls,
		RealFileEdit:       true,
		RealReplyChars:     realReplyChars,
		ForkTimeoutSeconds: int(DefaultForkTimeout / time.Second),
		MaxForks:           DefaultMaxForks,
		SummaryWords:       defaultSummaryWords,
	}
}

// SettingRange is the accepted range of one numeric setting.
type SettingRange struct{ Min, Max int }

// SettingRanges are the accepted ranges, by JSON name. The settle window
// stays below the 55 minutes after which a chat's cache has likely gone.
var SettingRanges = map[string]SettingRange{
	"report_quiet_seconds": {10, 1800},
	"settle_quiet_minutes": {1, 50},
	"settle_cap_minutes":   {5, 1440},
	"real_tool_calls":      {1, 200},
	"real_reply_chars":     {100, 100_000},
	"fork_timeout_seconds": {20, 600},
	"max_forks":            {1, 8},
	"summary_words":        {30, 1000},
}

func (s Settings) numbers() map[string]int {
	return map[string]int{
		"report_quiet_seconds": s.ReportQuietSeconds,
		"settle_quiet_minutes": s.SettleQuietMinutes,
		"settle_cap_minutes":   s.SettleCapMinutes,
		"real_tool_calls":      s.RealToolCalls,
		"real_reply_chars":     s.RealReplyChars,
		"fork_timeout_seconds": s.ForkTimeoutSeconds,
		"max_forks":            s.MaxForks,
		"summary_words":        s.SummaryWords,
	}
}

// Validate reports a value outside its range.
func (s Settings) Validate() error {
	for name, v := range s.numbers() {
		r := SettingRanges[name]
		if v < r.Min || v > r.Max {
			return fmt.Errorf("%s is %d; it must be between %d and %d", name, v, r.Min, r.Max)
		}
	}
	return nil
}

func (s Settings) ReportQuiet() time.Duration {
	return time.Duration(s.ReportQuietSeconds) * time.Second
}
func (s Settings) SettleQuiet() time.Duration {
	return time.Duration(s.SettleQuietMinutes) * time.Minute
}
func (s Settings) SettleCap() time.Duration { return time.Duration(s.SettleCapMinutes) * time.Minute }
func (s Settings) ForkTimeout() time.Duration {
	return time.Duration(s.ForkTimeoutSeconds) * time.Second
}

// ErrInvalidSettings wraps a validation failure.
var ErrInvalidSettings = errors.New("invalid summaries settings")

// SettingsStore keeps the settings in one file, readable by the owner
// only, written atomically.
type SettingsStore struct {
	b   settingsdb.Blob
	mu  sync.Mutex
	cur Settings
}

// NewSettingsStore loads path. A missing file gives the defaults; an
// unreadable or invalid one gives the defaults and is logged; a field
// missing from the file keeps its default.
func NewSettingsStore(path string) *SettingsStore {
	return NewSettingsStoreOn(settingsdb.File(path))
}

// NewSettingsStoreOn loads the settings kept in b (a file, or a reck.db
// row), as NewSettingsStore does.
func NewSettingsStoreOn(b settingsdb.Blob) *SettingsStore {
	st := &SettingsStore{b: b, cur: DefaultSettings()}
	raw, err := b.Load()
	if errors.Is(err, os.ErrNotExist) {
		return st
	}
	s := DefaultSettings()
	if err == nil {
		err = json.Unmarshal(raw, &s)
	}
	if err == nil {
		err = s.Validate()
	}
	if err != nil {
		slog.Warn("summaries: settings unreadable, using defaults", "in", b.String(), "err", err)
		return st
	}
	st.cur = s
	return st
}

// Get returns the current settings.
func (st *SettingsStore) Get() Settings {
	st.mu.Lock()
	defer st.mu.Unlock()
	return st.cur
}

// Set validates, stores and adopts new settings.
func (st *SettingsStore) Set(s Settings) error {
	if err := s.Validate(); err != nil {
		return fmt.Errorf("%w: %w", ErrInvalidSettings, err)
	}
	st.mu.Lock()
	defer st.mu.Unlock()
	raw, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	if err := st.b.Save(append(raw, '\n')); err != nil {
		return err
	}
	st.cur = s
	return nil
}

func writeFileAtomic(path string, v any) error {
	raw, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".summaries-settings-*.json")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return err
	}
	if _, err := tmp.Write(append(raw, '\n')); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}
