package main

import (
	"log/slog"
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
// enable; the daemon then keeps today's daemon-held ptys. With "on", each
// holder starts in its own systemd user scope when systemd is there
// (phase 3), else as a direct child that won't survive a restart; that is
// logged. unitPrefix names the scopes (tests use their own). It reports
// whether holders are on.
//
// Not before phase 4 is installed: until the daemon reattaches holders at
// boot, a chat whose holder survived a restart is orphaned and resumed a
// second time from its session.
func setupPaneHolders(mode, bin, unitPrefix string) (bool, error) {
	on, err := pty.ParsePaneHolderMode(mode)
	if err != nil || !on {
		return false, err
	}
	// Run the versioned file the install's link points at now, so a later
	// install that moves the link never changes a running daemon's binary.
	if resolved, err := filepath.EvalSymlinks(bin); err == nil && filepath.IsAbs(resolved) {
		bin = resolved
	}
	if err := pty.EnablePaneHolders(pty.PaneHolderConfig{Bin: bin, Scopes: true, UnitPrefix: unitPrefix}); err != nil {
		return false, err
	}
	if scoped, why := pty.PaneHolderScopes(); scoped {
		slog.Info("pane-holder: each chat runs in its own systemd scope and survives a daemon restart",
			"bin", bin, "unit", unitPrefix+"<pane id>.scope")
	} else {
		slog.Warn("pane-holder: chats run under holders but will NOT survive a daemon restart",
			"bin", bin, "reason", why)
	}
	return true, nil
}

// defaultPaneHolderPath is the installed holder, resolved to the versioned
// file it links to (see resolvePaneHolderPath). Only read with
// --pane-holder=on.
func defaultPaneHolderPath() string {
	home, _ := os.UserHomeDir()
	exe, _ := os.Executable()
	return resolvePaneHolderPath(paneHolderCandidates(home, exe))
}

// paneHolderCandidates lists where an installed holder can be, in order:
// the station install's link (~/.local/bin/reck-pane-holder, see
// ops/install-station-linux.sh), the system-wide install, and a binary
// next to reck-stationd (a dev build).
func paneHolderCandidates(home, exe string) []string {
	var out []string
	if home != "" {
		out = append(out, filepath.Join(home, ".local", "bin", "reck-pane-holder"))
	}
	out = append(out, "/usr/local/bin/reck-pane-holder")
	if exe != "" {
		out = append(out, filepath.Join(filepath.Dir(exe), "reck-pane-holder"))
	}
	return out
}

// resolvePaneHolderPath returns the first candidate that exists, with
// symlinks resolved: the install ships every holder build at its own
// versioned path (reck-pane-holder-<hash>, by rename, never overwritten
// while a holder runs it) and points the stable name at it. Nothing found:
// the first candidate, so the error names the canonical path.
func resolvePaneHolderPath(candidates []string) string {
	for _, c := range candidates {
		if r, err := filepath.EvalSymlinks(c); err == nil {
			if abs, err := filepath.Abs(r); err == nil {
				return abs
			}
		}
	}
	if len(candidates) == 0 {
		return ""
	}
	return candidates[0]
}
