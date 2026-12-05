package main

import (
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"testing"

	"github.com/rudie-verweij/reck-connect/daemon/internal/pty"
)

// testUnitPrefix keeps any scope a test makes (the enable-time probe)
// apart from the production reck-pane-* units.
const testUnitPrefix = "reck-test-pane-"

// The default flag value keeps holders off on every OS.
func TestSetupPaneHolders_defaultOff(t *testing.T) {
	t.Cleanup(pty.DisablePaneHolders)
	on, err := setupPaneHolders(defaultPaneHolderMode, "/usr/local/bin/reck-pane-holder", testUnitPrefix)
	if err != nil || on || pty.PaneHoldersEnabled() {
		t.Fatalf("default: on=%v err=%v enabled=%v; want off", on, err, pty.PaneHoldersEnabled())
	}
}

func TestSetupPaneHolders_badValue(t *testing.T) {
	t.Cleanup(pty.DisablePaneHolders)
	if _, err := setupPaneHolders("yes", "/x", testUnitPrefix); err == nil {
		t.Fatal("accepted --pane-holder=yes")
	}
	if pty.PaneHoldersEnabled() {
		t.Fatal("enabled after a bad value")
	}
}

// On a Mac, asking for holders is refused and the daemon stays on today's
// path.
func TestSetupPaneHolders_onRefusedOnDarwin(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("darwin only")
	}
	t.Cleanup(pty.DisablePaneHolders)
	on, err := setupPaneHolders("on", "/usr/local/bin/reck-pane-holder", testUnitPrefix)
	if err == nil || on || pty.PaneHoldersEnabled() {
		t.Fatalf("on=%v err=%v enabled=%v; want refused", on, err, pty.PaneHoldersEnabled())
	}
}

func TestSetupPaneHolders_onLinux(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("linux only")
	}
	t.Cleanup(pty.DisablePaneHolders)
	on, err := setupPaneHolders("on", "/usr/local/bin/reck-pane-holder", testUnitPrefix)
	if err != nil || !on || !pty.PaneHoldersEnabled() {
		t.Fatalf("on=%v err=%v enabled=%v; want on", on, err, pty.PaneHoldersEnabled())
	}
}

// The install ships each holder build at a versioned path and points a
// stable link at the current one. The daemon resolves the link, so every
// holder it starts runs a file that is never replaced in place.
func TestResolvePaneHolderPath_followsVersionLink(t *testing.T) {
	dir := t.TempDir()
	versioned := filepath.Join(dir, "reck-pane-holder-0123456789ab")
	if err := os.WriteFile(versioned, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "reck-pane-holder")
	if err := os.Symlink(filepath.Base(versioned), link); err != nil {
		t.Fatal(err)
	}
	missing := filepath.Join(dir, "nope", "reck-pane-holder")
	want, _ := filepath.EvalSymlinks(versioned)
	if got := resolvePaneHolderPath([]string{missing, link}); got != want {
		t.Fatalf("resolve = %q, want %q", got, want)
	}
	// Nothing installed: the first (canonical) path, for a clear error later.
	if got := resolvePaneHolderPath([]string{missing}); got != missing {
		t.Fatalf("resolve = %q, want %q", got, missing)
	}
}

// The station install's link comes first.
func TestPaneHolderCandidates(t *testing.T) {
	got := paneHolderCandidates("/home/u", "/opt/reck/reck-stationd")
	want := []string{
		"/home/u/.local/bin/reck-pane-holder",
		"/usr/local/bin/reck-pane-holder",
		"/opt/reck/reck-pane-holder",
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("candidates = %q, want %q", got, want)
	}
}
