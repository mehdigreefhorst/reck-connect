package main

import (
	"runtime"
	"testing"

	"github.com/rudie-verweij/reck-connect/daemon/internal/pty"
)

// The default flag value keeps holders off on every OS.
func TestSetupPaneHolders_defaultOff(t *testing.T) {
	t.Cleanup(pty.DisablePaneHolders)
	on, err := setupPaneHolders(defaultPaneHolderMode, "/usr/local/bin/reck-pane-holder")
	if err != nil || on || pty.PaneHoldersEnabled() {
		t.Fatalf("default: on=%v err=%v enabled=%v; want off", on, err, pty.PaneHoldersEnabled())
	}
}

func TestSetupPaneHolders_badValue(t *testing.T) {
	t.Cleanup(pty.DisablePaneHolders)
	if _, err := setupPaneHolders("yes", "/x"); err == nil {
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
	on, err := setupPaneHolders("on", "/usr/local/bin/reck-pane-holder")
	if err == nil || on || pty.PaneHoldersEnabled() {
		t.Fatalf("on=%v err=%v enabled=%v; want refused", on, err, pty.PaneHoldersEnabled())
	}
}

func TestSetupPaneHolders_onLinux(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("linux only")
	}
	t.Cleanup(pty.DisablePaneHolders)
	on, err := setupPaneHolders("on", "/usr/local/bin/reck-pane-holder")
	if err != nil || !on || !pty.PaneHoldersEnabled() {
		t.Fatalf("on=%v err=%v enabled=%v; want on", on, err, pty.PaneHoldersEnabled())
	}
}
