package main

import (
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"time"

	"github.com/rudie-verweij/reck-connect/daemon/internal/agent"
	"github.com/rudie-verweij/reck-connect/daemon/internal/pty"
)

// spoolLateDrainDelay is how long after it starts serving the daemon
// drains the event spools again: past the hooks' 2 s POST timeout plus the
// spool write's own bounded wait.
const spoolLateDrainDelay = 5 * time.Second

// spoolDrainInterval is how often the daemon drains the event spools of
// holder panes that have one while it serves.
const spoolDrainInterval = 30 * time.Second

// defaultPaneHolderMode is --pane-holder's default: "auto", on for a Linux
// station (phase 6 of docs/plans/chats-survive-daemon-restart.md), off on
// macOS (decision 4) and for a local daemon. See resolvePaneHolderMode.
const defaultPaneHolderMode = "auto"

// resolvePaneHolderMode turns the --pane-holder value into "on" or "off":
// "auto" (or empty) is on only for a station on Linux; any other value is
// passed on as given ("on" on a Mac is then refused by setupPaneHolders,
// and a bad value is an argv error there).
func resolvePaneHolderMode(flagValue, goos string, mode agent.DaemonMode) string {
	if flagValue != "auto" && flagValue != "" {
		return flagValue
	}
	if goos == "linux" && mode == agent.ModeStation {
		return "on"
	}
	return "off"
}

// paneHolderEnv names the env variable that sets the switch when no
// --pane-holder flag is given (the Linux unit reads ~/.config/reck/.env,
// which the installer keeps, so a choice there survives a reinstall).
const paneHolderEnv = "RECK_PANE_HOLDER"

// paneHolderSetting picks the switch's value: an explicit flag, else
// RECK_PANE_HOLDER, else the flag's default (auto). A bad env value is
// ignored (auto) and returned as an error to log: a typo in .env must not
// keep the daemon from starting.
func paneHolderSetting(flagSet bool, flagVal, env string) (string, error) {
	if flagSet || env == "" {
		return flagVal, nil
	}
	switch env {
	case "auto", "on", "off":
		return env, nil
	}
	return flagVal, fmt.Errorf("%s=%q is not auto, on or off; ignored", paneHolderEnv, env)
}

// holderPlan is what the daemon does with pane holders this run.
type holderPlan struct {
	// reattach: take back the holders an earlier run left (boot scan).
	reattach bool
	// startsNew: new chats start under a holder.
	startsNew bool
	// stopLeftovers: the switch is off; stop the holders an earlier run left.
	stopLeftovers bool
	// degraded: holders were asked for but could not be enabled (why).
	degraded string
}

// configurePaneHolders applies the resolved switch value (on|off). With
// "on" and a failed enable it does NOT behave like "off" (which would stop
// every chat still running in a holder): on Linux the running holders are
// still taken back, and only new chats start on daemon-held ptys. A bad
// value is an error (an argv problem).
func configurePaneHolders(mode, bin, unitPrefix, slice string) (holderPlan, error) {
	on, err := pty.ParsePaneHolderMode(mode)
	if err != nil {
		return holderPlan{}, err
	}
	if !on {
		return holderPlan{stopLeftovers: true}, nil
	}
	if _, err := setupPaneHolders(mode, bin, unitPrefix, slice); err != nil {
		if aerr := pty.AdoptPaneHolders(pty.PaneHolderConfig{Bin: bin, UnitPrefix: unitPrefix}, err.Error()); aerr != nil {
			// macOS: holders never run there; nothing to take back.
			return holderPlan{degraded: err.Error()}, nil
		}
		return holderPlan{reattach: true, degraded: err.Error()}, nil
	}
	return holderPlan{reattach: true, startsNew: true}, nil
}

// setupPaneHolders applies --pane-holder. A bad value is an error (an argv
// problem). "on" is refused on macOS (decision 4: holders are not
// supported there, see docs/reference/mac-no-prompt-check.md) and on any other failure to
// enable; the daemon then keeps today's daemon-held ptys. With "on", each
// holder starts in its own systemd user scope when systemd is there
// (phase 3), else as a direct child that won't survive a restart; that is
// logged. unitPrefix names the scopes and slice the slice new ones start
// in (tests use their own; "" none). It reports
// whether holders are on.
//
// With "on" the daemon also takes holders back at boot (phase 4,
// bootPaneHolders) and lets them run on at shutdown.
func setupPaneHolders(mode, bin, unitPrefix, slice string) (bool, error) {
	on, err := pty.ParsePaneHolderMode(mode)
	if err != nil || !on {
		return false, err
	}
	// Run the versioned file the install's link points at now, so a later
	// install that moves the link never changes a running daemon's binary.
	if resolved, err := filepath.EvalSymlinks(bin); err == nil && filepath.IsAbs(resolved) {
		bin = resolved
	}
	if runtime.GOOS != "darwin" { // refused there below, binary or not
		if err := checkHolderBinary(bin); err != nil {
			return false, err
		}
	}
	if err := pty.EnablePaneHolders(pty.PaneHolderConfig{Bin: bin, Scopes: true, UnitPrefix: unitPrefix, Slice: slice}); err != nil {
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

// checkHolderBinary: bin is an executable regular file. Without it every
// chat would fail to start; the daemon keeps daemon-held ptys instead.
func checkHolderBinary(bin string) error {
	fi, err := os.Stat(bin)
	switch {
	case err != nil:
		return fmt.Errorf("no pane holder binary at %s (install it with ops/install-pane-holder.sh): %w", bin, err)
	case !fi.Mode().IsRegular() || fi.Mode().Perm()&0o111 == 0:
		return fmt.Errorf("pane holder binary %s is not an executable file", bin)
	}
	return nil
}

// defaultPaneHolderPath is the installed holder, resolved to the versioned
// file it links to (see resolvePaneHolderPath). Only read with
// --pane-holder on.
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

// paneHolderBoot is the boot step for pane holders; it runs once, however
// many callers reach it (before the orchestrator's first round, and before
// RestoreOrphans).
var paneHolderBoot sync.Once

// bootPaneHolders takes back the chats that kept running in their holders
// through the restart (switch on, or an enable that failed: adopt only).
// With the switch off, holders an earlier run left are stopped, scopes and
// logs included, so RestoreOrphans resumes their chats exactly once.
// Before RestoreOrphans either way.
func bootPaneHolders(mgr *pty.Manager, plan holderPlan, unitPrefix string) {
	paneHolderBoot.Do(func() {
		if plan.reattach {
			mgr.ReattachHolders()
			return
		}
		if !plan.stopLeftovers {
			return
		}
		if r := mgr.StopLeftoverHolders("", unitPrefix); r.Stopped+r.Stale+r.Failed > 0 {
			slog.Warn("pane-holder off: holders left by an earlier run cleaned up",
				"stopped", r.Stopped, "stale", r.Stale, "unreachable", r.Failed)
		}
	})
}
