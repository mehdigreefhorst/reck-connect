package orchestrator

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// An orchestrator's credential and placed chats are files only its owner
// can read, and removing the orchestrator deletes them from disk.
func TestOrchestratorFiles_OwnerOnlyAndDeletedOnRemoval(t *testing.T) {
	e := newFileEnv(t)
	info, err := e.ctl.Create("Research")
	if err != nil {
		t.Fatal(err)
	}
	e.ctl.ViewFor(info.ID).Place("station|p1|s:1")
	token := filepath.Join(e.ctl.state, ".token-"+info.ID)
	view := filepath.Join(e.ctl.state, "view-"+info.ID+".json")
	for _, f := range []string{token, view} {
		st, err := os.Stat(f)
		if err != nil {
			t.Fatalf("%s: %v", f, err)
		}
		if mode := st.Mode().Perm(); mode != 0o600 {
			t.Errorf("%s has mode %o, want 600", filepath.Base(f), mode)
		}
	}
	if err := e.ctl.Remove(info.ID); err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{token, view} {
		if _, err := os.Stat(f); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("%s must be deleted on removal: %v", filepath.Base(f), err)
		}
	}
	// The first orchestrator's files are untouched.
	if _, err := os.Stat(filepath.Join(e.ctl.state, ".token")); err != nil {
		t.Errorf("the first's token: %v", err)
	}
}

// Each orchestrator backs off its own failed starts: one that keeps
// dying does not hold the others back.
func TestStartBackoff_IsPerOrchestrator(t *testing.T) {
	e := newEnv(t)
	e.ctl.SetStartTiming(2*time.Second, time.Hour)
	if err := e.ctl.SetSettings(Settings{UsePaneDefaults: false, ExtraArgs: []string{"--model", "BADMODEL"}}); err != nil {
		t.Fatal(err)
	}
	// The first fails with the user's flags, then without them: back-off.
	p, err := e.ctl.Ensure(80, 24)
	if err != nil {
		t.Fatal(err)
	}
	p.WaitForExit(2 * time.Second)
	waitStartFailures(t, e.ctl, 1)
	p, err = e.ctl.Ensure(80, 24)
	if err != nil {
		t.Fatal(err)
	}
	waitOutput(t, p, "ENV:")
	p.Kill()
	p.WaitForExit(2 * time.Second)
	waitStartFailures(t, e.ctl, 2)
	if _, err := e.ctl.Ensure(80, 24); !errors.Is(err, ErrStartBackoff) {
		t.Fatalf("the first must be backing off: %v", err)
	}

	info, err := e.ctl.Create("Research")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.ctl.EnsureFor(info.ID, 80, 24, nil); err != nil {
		t.Fatalf("another orchestrator must start while the first backs off: %v", err)
	}
	if _, err := e.ctl.Ensure(80, 24); !errors.Is(err, ErrStartBackoff) {
		t.Fatalf("the first is still backing off: %v", err)
	}
}
