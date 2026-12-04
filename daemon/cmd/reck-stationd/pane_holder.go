package main

import (
	"os"
	"path/filepath"

	"github.com/rudie-verweij/reck-connect/daemon/internal/pty"
)

// defaultPaneHolderMode keeps pane holders off everywhere until phase 6 of
// docs/plans/chats-survive-daemon-restart.md turns them on for the station.
const defaultPaneHolderMode = "off"

// setupPaneHolders applies --pane-holder. A bad value is an error (an argv
// problem). "on" is refused on macOS (decision 4: the Mac never starts a
// holder until the no-prompt check passes) and on any other failure to
// enable; the daemon then keeps today's daemon-held ptys. It reports
// whether holders are on.
func setupPaneHolders(mode, bin string) (bool, error) {
	on, err := pty.ParsePaneHolderMode(mode)
	if err != nil || !on {
		return false, err
	}
	if err := pty.EnablePaneHolders(pty.PaneHolderConfig{Bin: bin}); err != nil {
		return false, err
	}
	return true, nil
}

// defaultPaneHolderPath mirrors defaultPaneLauncherPath: the installed
// binary, else one next to reck-stationd. Only read with --pane-holder=on.
// Phase 3 moves this to the versioned install path.
func defaultPaneHolderPath() string {
	const installed = "/usr/local/bin/reck-pane-holder"
	if _, err := os.Stat(installed); err == nil {
		return installed
	}
	if exe, err := os.Executable(); err == nil {
		sibling := filepath.Join(filepath.Dir(exe), "reck-pane-holder")
		if _, err := os.Stat(sibling); err == nil {
			return sibling
		}
	}
	return installed
}
