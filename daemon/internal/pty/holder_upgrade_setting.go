package pty

import (
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"

	"github.com/rudie-verweij/reck-connect/proto"
)

// The holder-upgrade setting (holder_upgrade.go): on/off and its limits,
// persisted per daemon like the hibernation setting. On by default: it
// only ever acts on a Linux station whose chats run in pane holders.

// Defaults and accepted ranges, in minutes.
const (
	DefaultHolderUpgradeIdleMinutes             = 30
	DefaultHolderUpgradeOrchestratorIdleMinutes = 120
	DefaultHolderUpgradeGapMinutes              = 5

	MinHolderUpgradeIdleMinutes             = 5
	MaxHolderUpgradeIdleMinutes             = 1440
	MinHolderUpgradeOrchestratorIdleMinutes = 30
	MaxHolderUpgradeOrchestratorIdleMinutes = 10080
	MinHolderUpgradeGapMinutes              = 1
	MaxHolderUpgradeGapMinutes              = 240
)

// ErrInvalidHolderUpgradeSettings is returned for a value out of range.
var ErrInvalidHolderUpgradeSettings = errors.New("invalid holder upgrade settings")

// holderUpgradeFile is the persisted setting. A nil Enabled and zero
// minutes mean the defaults; OrchestratorIdleMinutes is a pointer because
// 0 is a choice there ("never").
type holderUpgradeFile struct {
	Enabled                 *bool `json:"enabled,omitempty"`
	IdleMinutes             int   `json:"idle_minutes,omitempty"`
	OrchestratorIdleMinutes *int  `json:"orchestrator_idle_minutes,omitempty"`
	GapMinutes              int   `json:"gap_minutes,omitempty"`
}

// holderUpgradeConfig is the setting in effect.
type holderUpgradeConfig struct {
	Enabled                 bool
	IdleMinutes             int
	OrchestratorIdleMinutes int // 0: never
	GapMinutes              int
}

func defaultHolderUpgradeConfig() holderUpgradeConfig {
	// Off until the owner turns it on: a sleep ends what runs in a chat,
	// and some of what runs can't be seen from here (holder_upgrade.go).
	return holderUpgradeConfig{
		Enabled:                 false,
		IdleMinutes:             DefaultHolderUpgradeIdleMinutes,
		OrchestratorIdleMinutes: DefaultHolderUpgradeOrchestratorIdleMinutes,
		GapMinutes:              DefaultHolderUpgradeGapMinutes,
	}
}

func validIdle(n int) bool {
	return n >= MinHolderUpgradeIdleMinutes && n <= MaxHolderUpgradeIdleMinutes
}
func validOrchIdle(n int) bool {
	return n == 0 || (n >= MinHolderUpgradeOrchestratorIdleMinutes && n <= MaxHolderUpgradeOrchestratorIdleMinutes)
}
func validGap(n int) bool { return n >= MinHolderUpgradeGapMinutes && n <= MaxHolderUpgradeGapMinutes }

// apply returns c with f's values; out-of-range values keep the current
// one (and are logged), so a hand-edited file can't switch the rule off
// silently or make it act at once.
func (c holderUpgradeConfig) apply(f holderUpgradeFile, path string) holderUpgradeConfig {
	if f.Enabled != nil {
		c.Enabled = *f.Enabled
	}
	if f.IdleMinutes != 0 {
		if validIdle(f.IdleMinutes) {
			c.IdleMinutes = f.IdleMinutes
		} else {
			slog.Warn("holder upgrade: idle_minutes out of range in settings; using the default", "path", path, "idle_minutes", f.IdleMinutes)
		}
	}
	if f.OrchestratorIdleMinutes != nil {
		if validOrchIdle(*f.OrchestratorIdleMinutes) {
			c.OrchestratorIdleMinutes = *f.OrchestratorIdleMinutes
		} else {
			slog.Warn("holder upgrade: orchestrator_idle_minutes out of range in settings; using the default", "path", path, "orchestrator_idle_minutes", *f.OrchestratorIdleMinutes)
		}
	}
	if f.GapMinutes != 0 {
		if validGap(f.GapMinutes) {
			c.GapMinutes = f.GapMinutes
		} else {
			slog.Warn("holder upgrade: gap_minutes out of range in settings; using the default", "path", path, "gap_minutes", f.GapMinutes)
		}
	}
	return c
}

func (c holderUpgradeConfig) file() holderUpgradeFile {
	enabled, orch := c.Enabled, c.OrchestratorIdleMinutes
	return holderUpgradeFile{Enabled: &enabled, IdleMinutes: c.IdleMinutes, OrchestratorIdleMinutes: &orch, GapMinutes: c.GapMinutes}
}

// LoadHolderUpgradeSettings reads the persisted setting from path and
// keeps path for later changes. A missing file means the defaults; an
// unreadable or malformed one is logged and also means the defaults.
func (m *Manager) LoadHolderUpgradeSettings(path string) {
	u := &m.holderUp
	cfg := defaultHolderUpgradeConfig()
	b, err := os.ReadFile(path)
	switch {
	case err == nil:
		var f holderUpgradeFile
		if jerr := json.Unmarshal(b, &f); jerr != nil {
			slog.Warn("holder upgrade: settings malformed; using the defaults", "path", path, "err", jerr)
		} else {
			cfg = cfg.apply(f, path)
		}
	case !errors.Is(err, os.ErrNotExist):
		slog.Warn("holder upgrade: settings unreadable; using the defaults", "path", path, "err", err)
	}
	u.mu.Lock()
	u.path = path
	u.cfg = &cfg
	u.mu.Unlock()
}

// holderUpgradeCfg is the setting in effect.
func (m *Manager) holderUpgradeCfg() holderUpgradeConfig {
	u := &m.holderUp
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.cfg == nil {
		return defaultHolderUpgradeConfig()
	}
	return *u.cfg
}

// HolderUpgradeSettings reports the setting and whether it can act here.
func (m *Manager) HolderUpgradeSettings() proto.HolderUpgradeSettings {
	c := m.holderUpgradeCfg()
	note := holderUpgradeUnavailable()
	return proto.HolderUpgradeSettings{
		Available:               note == "",
		Note:                    note,
		Paused:                  m.holderUpgradesPaused(),
		Enabled:                 c.Enabled,
		IdleMinutes:             c.IdleMinutes,
		OrchestratorIdleMinutes: c.OrchestratorIdleMinutes,
		GapMinutes:              c.GapMinutes,
	}
}

// ValidateHolderUpgradeUpdate checks u without applying anything.
func ValidateHolderUpgradeUpdate(u proto.HolderUpgradeSettingsUpdate) error {
	if v := u.IdleMinutes; v != nil && !validIdle(*v) {
		return fmt.Errorf("%w: idle_minutes must be %d to %d", ErrInvalidHolderUpgradeSettings, MinHolderUpgradeIdleMinutes, MaxHolderUpgradeIdleMinutes)
	}
	if v := u.OrchestratorIdleMinutes; v != nil && !validOrchIdle(*v) {
		return fmt.Errorf("%w: orchestrator_idle_minutes must be 0 (never) or %d to %d", ErrInvalidHolderUpgradeSettings, MinHolderUpgradeOrchestratorIdleMinutes, MaxHolderUpgradeOrchestratorIdleMinutes)
	}
	if v := u.GapMinutes; v != nil && !validGap(*v) {
		return fmt.Errorf("%w: gap_minutes must be %d to %d", ErrInvalidHolderUpgradeSettings, MinHolderUpgradeGapMinutes, MaxHolderUpgradeGapMinutes)
	}
	return nil
}

// UpdateHolderUpgradeSettings applies the fields set in u, all or none,
// and persists the result. It takes effect at the next check.
func (m *Manager) UpdateHolderUpgradeSettings(up proto.HolderUpgradeSettingsUpdate) (proto.HolderUpgradeSettings, error) {
	if err := ValidateHolderUpgradeUpdate(up); err != nil {
		return m.HolderUpgradeSettings(), err
	}
	u := &m.holderUp
	u.mu.Lock()
	cfg := defaultHolderUpgradeConfig()
	if u.cfg != nil {
		cfg = *u.cfg
	}
	if up.Enabled != nil {
		cfg.Enabled = *up.Enabled
	}
	if up.IdleMinutes != nil {
		cfg.IdleMinutes = *up.IdleMinutes
	}
	if up.OrchestratorIdleMinutes != nil {
		cfg.OrchestratorIdleMinutes = *up.OrchestratorIdleMinutes
	}
	if up.GapMinutes != nil {
		cfg.GapMinutes = *up.GapMinutes
	}
	if u.path != "" {
		if err := saveHolderUpgradeFile(u.path, cfg.file()); err != nil {
			u.mu.Unlock()
			return m.HolderUpgradeSettings(), err
		}
	}
	u.cfg = &cfg
	u.mu.Unlock()
	slog.Info("holder upgrade setting changed", "enabled", cfg.Enabled, "idle_minutes", cfg.IdleMinutes,
		"orchestrator_idle_minutes", cfg.OrchestratorIdleMinutes, "gap_minutes", cfg.GapMinutes)
	return m.HolderUpgradeSettings(), nil
}

func saveHolderUpgradeFile(path string, f holderUpgradeFile) error {
	b, err := json.Marshal(f)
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
