package pty

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"os/exec"
	"regexp"
	"strings"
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

// holderScopeEndTimeout bounds the scope stop at a holder's end, which runs
// inside a sleep or close: with a hung bus it must not push a sleep past
// hibernateKillTimeout. The holder is gone by then; the stop only collects
// jobs that escaped the chat's session, and the scope ends with its last
// process anyway.
var holderScopeEndTimeout = 5 * time.Second

// unitPrefixRe keeps unit names valid and free of glob or path characters.
var unitPrefixRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,31}$`)

// DefaultHolderSlice is the slice new holder scopes are started in (phase
// 7, after T3 Code's app-t3code-agents.slice): every chat under one node of
// the user manager's cgroup tree, where each scope's memory is read from
// its memory.current. Holders started before (in the user manager's
// default slice) are reattached and read the same way: a scope is found
// through its process's cgroup, wherever it sits. Tests use their own.
const DefaultHolderSlice = "reck-chats.slice"

// sliceRe keeps slice names valid: a unit name ending in .slice (a dash in
// it nests the slice, as systemd does: reck-chats.slice sits in
// reck.slice).
var sliceRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,57}\.slice$`)

// CheckHolderSlice reports whether s can name the holders' slice ("" is
// none).
func CheckHolderSlice(s string) error {
	if s == "" || sliceRe.MatchString(s) {
		return nil
	}
	return fmt.Errorf("pane holder slice must match %s, got %q", sliceRe.String(), s)
}

// systemdScope wraps holder starts in systemd-run.
type systemdScope struct {
	run    string // absolute path of systemd-run
	ctl    string // absolute path of systemctl
	prefix string // unit name prefix
	slice  string // slice the scopes start in; "" the user manager's default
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
	}
	if s.slice != "" {
		out = append(out, "--slice="+s.slice)
	}
	out = append(out, "--")
	return append(out, argv...)
}

// probeSlice creates a throw-away scope in slice, the way a holder start
// will. Replaceable in tests.
var probeSlice = func(s *systemdScope, slice string) error {
	var nonce [4]byte
	_, _ = rand.Read(nonce[:])
	unit := s.prefix + "probe-" + hex.EncodeToString(nonce[:]) + ".scope"
	return tryScopeArgv([]string{s.run, "--user", "--scope", "--quiet", "--collect",
		"--unit=" + unit, "--slice=" + slice, "--", "true"})
}

// useSlice makes new scopes start in slice when one can be made there.
// Otherwise they start where they always did, and a log line says why:
// the slice only groups chats for memory accounting, it never decides
// whether a chat survives a restart.
func (s *systemdScope) useSlice(slice string) {
	if slice == "" {
		return
	}
	if err := probeSlice(s, slice); err != nil {
		slog.Warn("pane-holder: cannot start scopes in the chats slice; holders start in the user manager's default slice instead",
			"slice", slice, "err", err)
		return
	}
	s.slice = slice
}

// clearStale stops a scope left under the pane's unit name, so the new
// holder's systemd-run doesn't fail with "unit already exists". The
// backend stops a scope when its holder ends (holderEnded); one is left
// only if the daemon died before that, while something that left the
// chat's session (a daemonised job) still ran in it. Nothing is touched while a holder still listens on the
// pane's socket: that one is not ours to end, and the start fails on its
// own.
func (s *systemdScope) clearStale(paneID, sock string) {
	if holderMayListen(sock) {
		return
	}
	// Exit code 5 ("not loaded") is the usual answer: nothing was left.
	s.stop(s.unit(paneID))
}

// stop stops a unit and waits for it (bounded). Errors are ignored: the
// usual one is "not loaded", nothing left.
func (s *systemdScope) stop(unit string) {
	s.systemctl("stop", unit)
}

// reset stops a unit and clears a failed state, so its name can be used
// for a new scope.
func (s *systemdScope) reset(unit string) {
	s.systemctl("stop", unit)
	s.systemctl("reset-failed", unit)
}

// holderMayListen reports whether a holder answers on sock, or may (a dial
// that failed for another reason than nobody listening): its scope is then
// not ours to stop.
func holderMayListen(sock string) bool {
	c, err := net.DialTimeout("unix", sock, time.Second)
	if err == nil {
		_ = c.Close()
		return true
	}
	return !holderAbsent(err)
}

// stopWithin is stop bounded by d.
func (s *systemdScope) stopWithin(unit string, d time.Duration) {
	s.systemctlWithin(d, "stop", unit)
}

func (s *systemdScope) systemctl(verb, unit string) {
	s.systemctlWithin(holderScopeCtlTimeout, verb, unit)
}

func (s *systemdScope) systemctlWithin(d time.Duration, verb, unit string) {
	ctx, cancel := context.WithTimeout(context.Background(), d)
	defer cancel()
	cmd := exec.CommandContext(ctx, s.ctl, "--user", verb, unit)
	cmd.WaitDelay = time.Second
	_ = cmd.Run()
}

// unitAlreadyThere reports a systemd-run failure caused by a unit of the
// same name that is still loaded.
func unitAlreadyThere(err error) bool {
	m := err.Error()
	return strings.Contains(m, "already exists") || strings.Contains(m, "already loaded")
}

// probeScope finds systemd-run and creates a throw-away scope with the
// environment a holder start has: a reachable user bus is not enough if
// scopes themselves can't be made. Replaceable in tests.
var probeScope = func(prefix string) (*systemdScope, error) {
	return probeSystemdScope(prefix, exec.LookPath, tryScope)
}

func probeSystemdScope(prefix string, lookPath func(string) (string, error), try func(run, unit string) error) (*systemdScope, error) {
	run, err := lookPath("systemd-run")
	if err != nil {
		return nil, fmt.Errorf("systemd-run not found: %w", err)
	}
	ctl, err := lookPath("systemctl")
	if err != nil {
		return nil, fmt.Errorf("systemctl not found: %w", err)
	}
	var nonce [4]byte
	_, _ = rand.Read(nonce[:])
	unit := prefix + "probe-" + hex.EncodeToString(nonce[:]) + ".scope"
	if err := try(run, unit); err != nil {
		return nil, fmt.Errorf("cannot create a systemd user scope: %w", err)
	}
	return &systemdScope{run: run, ctl: ctl, prefix: prefix}, nil
}

// scopeProbeArgv runs `true` in a scope named unit.
func scopeProbeArgv(run, unit string) []string {
	return []string{run, "--user", "--scope", "--quiet", "--collect", "--unit=" + unit, "--", "true"}
}

// tryScope runs `true` in a new scope, with the pane environment
// (systemd-run finds the bus through XDG_RUNTIME_DIR, which it carries).
func tryScope(run, unit string) error {
	return tryScopeArgv(scopeProbeArgv(run, unit))
}

// tryScopeArgv runs a probe argv (systemd-run … -- true).
func tryScopeArgv(argv []string) error {
	ctx, cancel := context.WithTimeout(context.Background(), holderScopeCtlTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	cmd.Env = paneBaseEnv()
	cmd.Dir = "/"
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

// CheckHolderUnitPrefix reports whether p can name pane holder scopes.
func CheckHolderUnitPrefix(p string) error { return checkUnitPrefix(p) }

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
