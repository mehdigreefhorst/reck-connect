package pty

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	rproto "github.com/rudie-verweij/reck-connect/proto"
)

func TestHolderUpgradeSettings_defaultsPersistAndValidate(t *testing.T) {
	path := filepath.Join(t.TempDir(), "holder-upgrade.json")
	m := NewManager(nil, nil, "", nil)
	m.LoadHolderUpgradeSettings(path) // missing file: defaults
	s := m.HolderUpgradeSettings()
	// Off until the owner turns it on (review).
	if s.Enabled || s.IdleMinutes != 30 || s.OrchestratorIdleMinutes != 120 || s.GapMinutes != 5 {
		t.Fatalf("defaults = %+v", s)
	}

	off, idle, never, gap := false, 45, 0, 10
	got, err := m.UpdateHolderUpgradeSettings(rproto.HolderUpgradeSettingsUpdate{
		Enabled: &off, IdleMinutes: &idle, OrchestratorIdleMinutes: &never, GapMinutes: &gap})
	if err != nil {
		t.Fatal(err)
	}
	if got.Enabled || got.IdleMinutes != 45 || got.OrchestratorIdleMinutes != 0 || got.GapMinutes != 10 {
		t.Fatalf("after update = %+v", got)
	}
	if fi, err := os.Stat(path); err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("settings file: %v %v", fi, err)
	}

	// A new daemon run reads the same choice back, 0 ("never") included.
	m2 := NewManager(nil, nil, "", nil)
	m2.LoadHolderUpgradeSettings(path)
	if s := m2.HolderUpgradeSettings(); s.Enabled || s.IdleMinutes != 45 || s.OrchestratorIdleMinutes != 0 || s.GapMinutes != 10 {
		t.Fatalf("reloaded = %+v", s)
	}

	// One bad field rejects the whole update and changes nothing.
	for _, u := range []rproto.HolderUpgradeSettingsUpdate{
		{IdleMinutes: intp(4)}, {IdleMinutes: intp(1441)},
		{OrchestratorIdleMinutes: intp(10)}, {OrchestratorIdleMinutes: intp(10081)},
		{GapMinutes: intp(0)}, {GapMinutes: intp(241)},
		{Enabled: &off, IdleMinutes: intp(60), GapMinutes: intp(-1)},
	} {
		if _, err := m2.UpdateHolderUpgradeSettings(u); !errors.Is(err, ErrInvalidHolderUpgradeSettings) {
			t.Fatalf("update %+v: err = %v, want invalid", u, err)
		}
	}
	if s := m2.HolderUpgradeSettings(); s.IdleMinutes != 45 || s.GapMinutes != 10 {
		t.Fatalf("a rejected update changed the setting: %+v", s)
	}
}

// A hand-edited file with values out of range keeps the defaults for
// those; a malformed file means the defaults.
func TestHolderUpgradeSettings_badFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "h.json")
	if err := os.WriteFile(path, []byte(`{"idle_minutes":1,"gap_minutes":9999,"orchestrator_idle_minutes":5}`), 0o600); err != nil {
		t.Fatal(err)
	}
	m := NewManager(nil, nil, "", nil)
	m.LoadHolderUpgradeSettings(path)
	if s := m.HolderUpgradeSettings(); s.Enabled || s.IdleMinutes != 30 || s.GapMinutes != 5 || s.OrchestratorIdleMinutes != 120 {
		t.Fatalf("out of range = %+v", s)
	}
	if err := os.WriteFile(path, []byte(`{nope`), 0o600); err != nil {
		t.Fatal(err)
	}
	m.LoadHolderUpgradeSettings(path)
	if s := m.HolderUpgradeSettings(); s.Enabled || s.IdleMinutes != 30 {
		t.Fatalf("malformed = %+v", s)
	}
}
