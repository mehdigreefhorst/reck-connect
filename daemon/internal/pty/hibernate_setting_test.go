package pty

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/rudie-verweij/reck-connect/daemon/internal/config"
	"github.com/rudie-verweij/reck-connect/proto"
)

func newSettingManager(t *testing.T, path string, after time.Duration) *Manager {
	t.Helper()
	return NewManagerFromConfig(ManagerConfig{
		Projects:              []config.Project{},
		ClaudeCmd:             []string{"/bin/sh"},
		HibernateAfter:        after,
		HibernateSettingsPath: path,
	})
}

// Hibernation is opt-in: a station that never chose it keeps every pane
// alive, exactly as before the feature existed.
func TestHibernation_OffByDefault(t *testing.T) {
	m := newSettingManager(t, filepath.Join(t.TempDir(), "hibernation.json"), 75*time.Minute)
	got := m.HibernationSettings()
	if got.Enabled {
		t.Fatal("hibernation must be off until the user turns it on")
	}
	if !got.Available || got.AfterSeconds != 75*60 {
		t.Fatalf("settings = %+v, want available with after_seconds 4500", got)
	}
	if m.hibernateWindow() != 0 {
		t.Fatalf("window = %v, want 0 while off", m.hibernateWindow())
	}
}

func TestHibernation_EnablePersistsAcrossRestart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "hibernation.json")
	m := newSettingManager(t, path, 75*time.Minute)
	got, err := m.SetHibernationEnabled(true)
	if err != nil {
		t.Fatal(err)
	}
	if !got.Enabled || m.hibernateWindow() != 75*time.Minute {
		t.Fatalf("after enable: settings=%+v window=%v", got, m.hibernateWindow())
	}
	// A new daemon reading the same file starts enabled.
	m2 := newSettingManager(t, path, 75*time.Minute)
	if !m2.HibernationSettings().Enabled {
		t.Fatal("enabled choice was not persisted")
	}
	if _, err := m2.SetHibernationEnabled(false); err != nil {
		t.Fatal(err)
	}
	if newSettingManager(t, path, 75*time.Minute).HibernationSettings().Enabled {
		t.Fatal("disabled choice was not persisted")
	}
}

// A manager built without hibernation (HibernateAfter 0) cannot have the
// setting turned on.
func TestHibernation_FlagZeroMakesItUnavailable(t *testing.T) {
	m := newSettingManager(t, filepath.Join(t.TempDir(), "hibernation.json"), 0)
	if _, err := m.SetHibernationEnabled(true); err == nil {
		t.Fatal("enabling must fail on a manager built without hibernation")
	}
	if got := m.HibernationSettings(); got.Enabled || got.Available {
		t.Fatalf("settings = %+v, want disabled and unavailable", got)
	}
}

func TestHibernation_CorruptSettingsFileMeansOff(t *testing.T) {
	path := filepath.Join(t.TempDir(), "hibernation.json")
	if err := os.WriteFile(path, []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if newSettingManager(t, path, 75*time.Minute).HibernationSettings().Enabled {
		t.Fatal("an unreadable settings file must not switch hibernation on")
	}
}

// Turning the setting on at runtime makes the next sweep act, and turning
// it off stops further sweeps; panes already asleep stay asleep.
func TestHibernation_ToggleAtRuntimeGovernsSweep(t *testing.T) {
	e := newHibEnv(t)
	e.mgr.hibernateAfter = testHibernateAfter
	e.mgr.hibernateOff.Store(true)
	withMemory(e.mgr, lowMemory)
	pane, _ := e.claudePane(t, CreatePaneOptions{})
	future := time.Now().Add(2 * testHibernateAfter)
	if n := e.mgr.hibernateSweep(future); n != 0 {
		t.Fatalf("sweep hibernated %d panes while the setting is off", n)
	}
	if _, err := e.mgr.SetHibernationEnabled(true); err != nil {
		t.Fatal(err)
	}
	if n := e.mgr.hibernateSweep(future); n != 1 {
		t.Fatalf("sweep hibernated %d panes after enabling, want 1", n)
	}
	if _, err := e.mgr.SetHibernationEnabled(false); err != nil {
		t.Fatal(err)
	}
	if pane.State() != proto.PaneStateHibernated {
		t.Fatalf("state = %q; turning the setting off must not wake sleeping panes", pane.State())
	}
}

// Out-of-range limits in the settings file are ignored, not applied.
func TestHibernation_LoadIgnoresOutOfRangeLimits(t *testing.T) {
	path := filepath.Join(t.TempDir(), "hibernation.json")
	if err := os.WriteFile(path, []byte(`{"enabled":true,"floor_percent":99,"budget_mb":100}`), 0o600); err != nil {
		t.Fatal(err)
	}
	got := newSettingManager(t, path, 75*time.Minute).HibernationSettings()
	if !got.Enabled || got.FloorPercent != DefaultFloorPercent() || got.BudgetMB != 0 {
		t.Fatalf("settings = %+v, want enabled with default floor and no budget", got)
	}
}
