package pty

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"os/exec"
	"regexp"
	"time"
)

// Holders in their own systemd user scope (phase 3 of
// docs/plans/chats-survive-daemon-restart.md). reck-stationd.service keeps
// systemd's default KillMode=control-group, so everything in the service's
// cgroup dies when it stops or restarts. A holder started as
//
//	systemd-run --user --scope --unit=reck-pane-<id>.scope -- reck-pane-holder ...
//
// is moved into a scope of its own before it execs (systemd-run --scope
// execs in place, so the pid stays the same), and the chat and every job it
// starts are born there. Restarting the daemon then touches none of them.

// DefaultHolderUnitPrefix names the production scopes:
// reck-pane-<pane id>.scope. Tests use their own prefix.
const DefaultHolderUnitPrefix = "reck-pane-"

// holderScopeStopTimeout is the scope's TimeoutStopSec: how long systemd
// waits after SIGTERM before it SIGKILLs what is left in the scope. The
// holder itself needs about 2 s (its stop grace).
const holderScopeStopTimeout = "5"

// holderScopeCtlTimeout bounds one systemctl call.
var holderScopeCtlTimeout = 10 * time.Second

// unitPrefixRe keeps unit names valid and free of glob or path characters.
var unitPrefixRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,31}$`)

// systemdScope wraps holder starts in systemd-run.
type systemdScope struct {
	run    string // absolute path of systemd-run
	ctl    string // absolute path of systemctl
	prefix string // unit name prefix
}

// unit is the scope unit name for a pane.
func (s *systemdScope) unit(paneID string) string { return s.prefix + paneID + ".scope" }

// wrap returns argv run inside the pane's scope.
func (s *systemdScope) wrap(paneID string, argv []string) []string {
	out := []string{
		s.run,
		"--user", "--scope", "--quiet", "--collect",
		"--unit=" + s.unit(paneID),
		"--property=TimeoutStopSec=" + holderScopeStopTimeout,
		"--",
	}
	return append(out, argv...)
}

// clearStale stops a scope left under the pane's unit name, so the new
// holder's systemd-run doesn't fail with "unit already exists". A scope
// outlives its holder only while something that left the chat's session
// (a daemonised job) still runs in it; sleep and close end a chat's jobs
// by design. Nothing is touched while a holder still listens on the
// pane's socket: that one is not ours to end, and the start fails on its
// own.
func (s *systemdScope) clearStale(paneID, sock string) {
	if c, err := net.DialTimeout("unix", sock, time.Second); err == nil {
		_ = c.Close()
		return
	} else if !holderAbsent(err) {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), holderScopeCtlTimeout)
	defer cancel()
	// Exit code 5 ("not loaded") is the usual answer: nothing was left.
	_ = exec.CommandContext(ctx, s.ctl, "--user", "stop", s.unit(paneID)).Run()
}

// probeScope finds systemd-run and checks that the user manager answers,
// with the environment a holder start would have. Replaceable in tests.
var probeScope = func(prefix string) (*systemdScope, error) {
	return probeSystemdScope(prefix, exec.LookPath, userManagerReachable)
}

func probeSystemdScope(prefix string, lookPath func(string) (string, error), reachable func(ctl string) error) (*systemdScope, error) {
	run, err := lookPath("systemd-run")
	if err != nil {
		return nil, fmt.Errorf("systemd-run not found: %w", err)
	}
	ctl, err := lookPath("systemctl")
	if err != nil {
		return nil, fmt.Errorf("systemctl not found: %w", err)
	}
	if err := reachable(ctl); err != nil {
		return nil, fmt.Errorf("systemd user bus not reachable: %w", err)
	}
	return &systemdScope{run: run, ctl: ctl, prefix: prefix}, nil
}

// userManagerReachable asks the user manager for its version, with the
// pane environment (systemd-run finds the bus through XDG_RUNTIME_DIR,
// which that environment carries).
func userManagerReachable(ctl string) error {
	ctx, cancel := context.WithTimeout(context.Background(), holderScopeCtlTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, ctl, "--user", "show", "--property=Version", "--value")
	cmd.Env = paneBaseEnv()
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("%w: %s", err, trimOutput(out))
	}
	return nil
}

func trimOutput(b []byte) string {
	const max = 512
	if len(b) > max {
		b = b[:max]
	}
	return string(regexp.MustCompile(`\s+`).ReplaceAll(b, []byte(" ")))
}

// checkUnitPrefix validates a configured unit prefix.
func checkUnitPrefix(p string) error {
	if !unitPrefixRe.MatchString(p) {
		return errors.New("pane holder unit prefix must match " + unitPrefixRe.String() + ", got " + fmt.Sprintf("%q", p))
	}
	return nil
}

func logScopeFallback(why string) {
	slog.Warn("pane-holder: systemd user scopes unavailable; holders start as daemon children and will NOT survive a daemon restart",
		"reason", why)
}
