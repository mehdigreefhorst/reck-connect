package pty

import (
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"time"

	"github.com/rudie-verweij/reck-connect/proto"
)

// ErrHibernationUnavailable is returned when the setting is switched on
// in a manager built without hibernation (ManagerConfig.HibernateAfter 0).
var ErrHibernationUnavailable = errors.New("hibernation is unavailable on this daemon")

// hibernationFile is the persisted setting. Zero limits mean the
// defaults (floor DefaultFloorPercent, no budget).
// Limits accepted for the memory rule.
const (
	MinFloorPercent = 10
	MaxFloorPercent = 60
	MinBudgetMB     = 512
	MaxBudgetMB     = 65536
)

// ErrInvalidHibernationLimits is returned for a floor or budget outside
// the accepted range.
var ErrInvalidHibernationLimits = errors.New("invalid hibernation limits")

type hibernationFile struct {
	Enabled      bool `json:"enabled"`
	FloorPercent int  `json:"floor_percent,omitempty"`
	BudgetMB     int  `json:"budget_mb,omitempty"`
}

// loadHibernationFile reads the persisted choice. A missing or
// unreadable file means off with default limits: hibernation is opt-in.
func loadHibernationFile(path string) hibernationFile {
	b, err := os.ReadFile(path)
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			slog.Warn("hibernation: settings unreadable; staying off", "path", path, "err", err)
		}
		return hibernationFile{}
	}
	var f hibernationFile
	if err := json.Unmarshal(b, &f); err != nil {
		slog.Warn("hibernation: settings malformed; staying off", "path", path, "err", err)
		return hibernationFile{}
	}
	return f
}

// loadHibernationSettings applies the persisted setting to the manager.
func (m *Manager) loadHibernationSettings(path string) {
	f := loadHibernationFile(path)
	if f.FloorPercent != 0 && (f.FloorPercent < MinFloorPercent || f.FloorPercent > MaxFloorPercent) {
		slog.Warn("hibernation: floor_percent out of range in settings; using the default", "path", path, "floor_percent", f.FloorPercent)
		f.FloorPercent = 0
	}
	if f.BudgetMB != 0 && (f.BudgetMB < MinBudgetMB || f.BudgetMB > MaxBudgetMB) {
		slog.Warn("hibernation: budget_mb out of range in settings; no budget", "path", path, "budget_mb", f.BudgetMB)
		f.BudgetMB = 0
	}
	m.hibernateOff.Store(!f.Enabled)
	m.memSleep.floorPct.Store(int64(f.FloorPercent))
	m.memSleep.budgetMB.Store(int64(f.BudgetMB))
}

// currentHibernationFile is the setting as it would be persisted now.
func (m *Manager) currentHibernationFile() hibernationFile {
	return hibernationFile{
		Enabled:      !m.hibernateOff.Load(),
		FloorPercent: int(m.memSleep.floorPct.Load()),
		BudgetMB:     int(m.memSleep.budgetMB.Load()),
	}
}

func saveHibernationFile(path string, f hibernationFile) error {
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

// hibernateWindow is non-zero while hibernation (and lazy restore) is
// on. The value itself is only the chat list's "recently active" window;
// chats sleep by memory, not by idle time.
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
		FloorPercent: m.memFloorPercent(),
		BudgetMB:     int(m.memBudget() >> 20),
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
		f := m.currentHibernationFile()
		f.Enabled = enabled
		if err := saveHibernationFile(m.hibernateSettingsPath, f); err != nil {
			return m.HibernationSettings(), err
		}
	}
	m.hibernateOff.Store(!enabled)
	slog.Info("hibernation setting changed", "enabled", enabled)
	return m.HibernationSettings(), nil
}

// ValidateHibernationUpdate checks the limits in u without applying
// anything.
func ValidateHibernationUpdate(u proto.HibernationSettingsUpdate) error {
	if f := u.FloorPercent; f != nil && (*f < MinFloorPercent || *f > MaxFloorPercent) {
		return fmt.Errorf("%w: floor_percent must be %d to %d", ErrInvalidHibernationLimits, MinFloorPercent, MaxFloorPercent)
	}
	if b := u.BudgetMB; b != nil && *b != 0 && (*b < MinBudgetMB || *b > MaxBudgetMB) {
		return fmt.Errorf("%w: budget_mb must be 0 or %d to %d", ErrInvalidHibernationLimits, MinBudgetMB, MaxBudgetMB)
	}
	return nil
}

// UpdateHibernationSettings applies the fields set in u, all or none,
// and persists the result. New limits take effect at the next memory
// check.
func (m *Manager) UpdateHibernationSettings(u proto.HibernationSettingsUpdate) (proto.HibernationSettings, error) {
	if err := ValidateHibernationUpdate(u); err != nil {
		return m.HibernationSettings(), err
	}
	if u.Enabled != nil && *u.Enabled && m.hibernateAfter <= 0 {
		return m.HibernationSettings(), ErrHibernationUnavailable
	}
	f := m.currentHibernationFile()
	if u.Enabled != nil {
		f.Enabled = *u.Enabled
	}
	if u.FloorPercent != nil {
		f.FloorPercent = *u.FloorPercent
	}
	if u.BudgetMB != nil {
		f.BudgetMB = *u.BudgetMB
	}
	if m.hibernateSettingsPath != "" {
		if err := saveHibernationFile(m.hibernateSettingsPath, f); err != nil {
			return m.HibernationSettings(), err
		}
	}
	m.hibernateOff.Store(!f.Enabled)
	m.memSleep.floorPct.Store(int64(f.FloorPercent))
	m.memSleep.budgetMB.Store(int64(f.BudgetMB))
	slog.Info("hibernation setting changed", "enabled", f.Enabled, "floor_percent", m.memFloorPercent(), "budget_mb", f.BudgetMB)
	return m.HibernationSettings(), nil
}
