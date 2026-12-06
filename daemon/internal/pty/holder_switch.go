package pty

import (
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"runtime"
	"sync"
)

// The pane-holder switch (--pane-holder=off|on). Off by default everywhere:
// panes use the daemon-held pty exactly as before. On (Linux only) starts
// every new pane's child under a reck-pane-holder. See
// docs/plans/chats-survive-daemon-restart.md, phase 2.

// ErrPaneHolderRefusedOnDarwin is returned when pane holders are asked for
// on macOS. Decision 4 of the plan: the Mac never starts a holder. The
// check that a holder causes no new privacy prompt could not be done
// safely (phase 8), so Mac holders (phase 9) are dropped; see
// docs/reference/mac-no-prompt-check.md.
var ErrPaneHolderRefusedOnDarwin = errors.New("pane holders are not supported on macOS (see docs/reference/mac-no-prompt-check.md)")

// PaneHolderConfig configures holder-backed panes.
type PaneHolderConfig struct {
	// Bin is the absolute path of the reck-pane-holder binary.
	Bin string
	// Dir is the holder socket dir; empty means the holder's default
	// (~/.reck/holders).
	Dir string
	// Scopes starts each holder in its own systemd user scope, out of the
	// daemon's cgroup, when systemd-run and the user bus are there (phase
	// 3). Without them holders still start, as the daemon's children, and
	// won't survive a daemon restart; PaneHolderScopes says why.
	Scopes bool
	// UnitPrefix names the scopes: <prefix><pane id>.scope. Empty means
	// DefaultHolderUnitPrefix.
	UnitPrefix string
	// Slice is the systemd slice new scopes start in (DefaultHolderSlice
	// in production); empty starts them in the user manager's default
	// slice. A slice that can't be used is logged and skipped.
	Slice string
}

var (
	holderMu         sync.Mutex
	activeHolderHost holderHost // nil: switch off
	holderScopeNote  string     // why new holders get no scope; "" when they do
	// holderAdoptOnly: the host only takes back (and stops, cleans up)
	// holders an earlier run left; new chats start on daemon-held ptys.
	// holderDegraded says why holders could not be enabled.
	holderAdoptOnly bool
	holderDegraded  string
)

// ParsePaneHolderMode reads the --pane-holder flag value: "off" or "on".
func ParsePaneHolderMode(s string) (bool, error) {
	switch s {
	case "off":
		return false, nil
	case "on":
		return true, nil
	}
	return false, fmt.Errorf("--pane-holder must be off or on, got %q", s)
}

// EnablePaneHolders turns the switch on for panes started from now on. It
// refuses on macOS and leaves the switch off on any error.
func EnablePaneHolders(cfg PaneHolderConfig) error {
	return enablePaneHolders(runtime.GOOS, cfg)
}

func enablePaneHolders(goos string, cfg PaneHolderConfig) error {
	if goos == "darwin" {
		return ErrPaneHolderRefusedOnDarwin
	}
	if cfg.Bin == "" || !filepath.IsAbs(cfg.Bin) {
		return fmt.Errorf("pane holder binary must be an absolute path, got %q", cfg.Bin)
	}
	host := &execHolderHost{goos: goos, bin: cfg.Bin, dir: cfg.Dir}
	note := "systemd scopes not requested"
	if cfg.Scopes {
		prefix := cfg.UnitPrefix
		if prefix == "" {
			prefix = DefaultHolderUnitPrefix
		}
		if err := checkUnitPrefix(prefix); err != nil {
			return err
		}
		if err := CheckHolderSlice(cfg.Slice); err != nil {
			return err
		}
		scope, err := probeScope(prefix)
		if err != nil {
			note = err.Error()
			logScopeFallback(note)
		} else {
			scope.useSlice(cfg.Slice)
			host.scope, note = scope, ""
		}
	}
	holderMu.Lock()
	holderScopeNote = note
	holderMu.Unlock()
	setPaneHolderHost(host)
	return nil
}

// PaneHolderScopes reports whether new holders start in their own systemd
// scope (and so survive a daemon restart), and if not, why.
func PaneHolderScopes() (bool, string) {
	holderMu.Lock()
	defer holderMu.Unlock()
	h, ok := activeHolderHost.(*execHolderHost)
	switch {
	case activeHolderHost != nil && holderAdoptOnly:
		return false, "new chats start without a holder: " + holderDegraded
	case !ok:
		return false, "pane holders are off"
	}
	return h.scope != nil, holderScopeNote
}

// AdoptPaneHolders is the fallback when enabling holders failed (reason):
// the holders an earlier run left are still taken back at boot (reattach
// needs no holder binary), stopped and cleaned up as usual, but every new
// chat starts on a daemon-held pty. Refused on macOS, like enabling.
func AdoptPaneHolders(cfg PaneHolderConfig, reason string) error {
	if runtime.GOOS == "darwin" {
		return ErrPaneHolderRefusedOnDarwin
	}
	host := &execHolderHost{goos: runtime.GOOS, bin: cfg.Bin, dir: cfg.Dir}
	prefix := cfg.UnitPrefix
	if prefix == "" {
		prefix = DefaultHolderUnitPrefix
	}
	// A scope handle for stopping and checking adopted holders' scopes; no
	// probe, nothing is started in it.
	if ctl, err := exec.LookPath("systemctl"); err == nil && checkUnitPrefix(prefix) == nil {
		host.scope = &systemdScope{ctl: ctl, prefix: prefix}
	}
	setAdoptOnlyHolderHost(host, reason)
	return nil
}

// PaneHoldersDegraded reports whether holders were asked for but only the
// running ones are taken back (AdoptPaneHolders), and why.
func PaneHoldersDegraded() (bool, string) {
	holderMu.Lock()
	defer holderMu.Unlock()
	return activeHolderHost != nil && holderAdoptOnly, holderDegraded
}

// DisablePaneHolders turns the switch off for panes started from now on.
// Panes already running on a holder keep it.
func DisablePaneHolders() { setPaneHolderHost(nil) }

// PaneHoldersEnabled reports whether new panes start under a holder.
func PaneHoldersEnabled() bool { return holderHostForStart() != nil }

func setPaneHolderHost(h holderHost) {
	holderMu.Lock()
	activeHolderHost = h
	holderAdoptOnly, holderDegraded = false, ""
	holderMu.Unlock()
}

func setAdoptOnlyHolderHost(h holderHost, reason string) {
	holderMu.Lock()
	activeHolderHost = h
	holderAdoptOnly, holderDegraded = true, reason
	holderMu.Unlock()
}

// holderHostForStart is the host new panes start under; nil when they
// start on a daemon-held pty (switch off, or adopt only).
func holderHostForStart() holderHost {
	holderMu.Lock()
	defer holderMu.Unlock()
	if holderAdoptOnly {
		return nil
	}
	return activeHolderHost
}

func currentHolderHost() holderHost {
	holderMu.Lock()
	defer holderMu.Unlock()
	return activeHolderHost
}
