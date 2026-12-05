package pty

import (
	"errors"
	"fmt"
	"path/filepath"
	"runtime"
	"sync"
)

// The pane-holder switch (--pane-holder=off|on). Off by default everywhere:
// panes use the daemon-held pty exactly as before. On (Linux only) starts
// every new pane's child under a reck-pane-holder. See
// docs/plans/chats-survive-daemon-restart.md, phase 2.

// ErrPaneHolderRefusedOnDarwin is returned when pane holders are asked for
// on macOS. Decision 4 of the plan: the Mac never starts a holder until a
// check on a real Mac shows no Accessibility prompt appears (phase 8).
var ErrPaneHolderRefusedOnDarwin = errors.New("pane holders are not allowed on macOS (no-prompt check pending)")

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
}

var (
	holderMu         sync.Mutex
	activeHolderHost holderHost // nil: switch off
	holderScopeNote  string     // why new holders get no scope; "" when they do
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
		scope, err := probeScope(prefix)
		if err != nil {
			note = err.Error()
			logScopeFallback(note)
		} else {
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
	h, ok := currentHolderHost().(*execHolderHost)
	if !ok {
		return false, "pane holders are off"
	}
	holderMu.Lock()
	defer holderMu.Unlock()
	return h.scope != nil, holderScopeNote
}

// DisablePaneHolders turns the switch off for panes started from now on.
// Panes already running on a holder keep it.
func DisablePaneHolders() { setPaneHolderHost(nil) }

// PaneHoldersEnabled reports whether new panes start under a holder.
func PaneHoldersEnabled() bool { return currentHolderHost() != nil }

func setPaneHolderHost(h holderHost) {
	holderMu.Lock()
	activeHolderHost = h
	holderMu.Unlock()
}

func currentHolderHost() holderHost {
	holderMu.Lock()
	defer holderMu.Unlock()
	return activeHolderHost
}
