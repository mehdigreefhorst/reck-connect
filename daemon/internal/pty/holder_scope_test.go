package pty

import (
	"errors"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

// Phase 3 of docs/plans/chats-survive-daemon-restart.md: holders start in
// their own systemd user scope. These tests need no systemd: they check the
// argv, the probe and the fallback decision. The tests that start real
// processes through a fake systemd-run and a fake launcher are in
// holder_scope_start_test.go; the real-systemd ones in
// holder_scope_linux_test.go.

func TestSystemdScopeWrap(t *testing.T) {
	s := &systemdScope{run: "/usr/bin/systemd-run", ctl: "/usr/bin/systemctl", prefix: "reck-pane-"}
	holderArgv := []string{"/h/reck-pane-holder-abc", "--id", "p_0123", "--", "claude", "--resume", "x"}
	got := s.wrap("p_0123", holderArgv)
	want := []string{
		"/usr/bin/systemd-run",
		"--user", "--scope", "--quiet", "--collect",
		"--unit=reck-pane-p_0123.scope",
		"--property=TimeoutStopSec=5",
		"--",
		"/h/reck-pane-holder-abc", "--id", "p_0123", "--", "claude", "--resume", "x",
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("wrap =\n%q\nwant\n%q", got, want)
	}
	if u := s.unit("p_0123"); u != "reck-pane-p_0123.scope" {
		t.Fatalf("unit = %q", u)
	}
}

func TestProbeSystemdScope(t *testing.T) {
	found := func(missing string) func(string) (string, error) {
		return func(name string) (string, error) {
			if name == missing {
				return "", exec.ErrNotFound
			}
			return "/usr/bin/" + name, nil
		}
	}
	var tried []string
	scopeOK := func(run, unit string) error { tried = append(tried, run+" "+unit); return nil }
	scopeDenied := func(string, string) error { return errors.New("Failed to start transient scope unit: Access denied") }

	if _, err := probeSystemdScope("reck-pane-", found("systemd-run"), scopeOK); err == nil || !strings.Contains(err.Error(), "systemd-run") {
		t.Fatalf("no systemd-run: err = %v", err)
	}
	if _, err := probeSystemdScope("reck-pane-", found("systemctl"), scopeOK); err == nil || !strings.Contains(err.Error(), "systemctl") {
		t.Fatalf("no systemctl: err = %v", err)
	}
	if len(tried) != 0 {
		t.Fatalf("tried a scope without the tools: %q", tried)
	}
	// The probe creates a real (throw-away) scope: a reachable bus is not
	// enough if scopes themselves can't be made.
	if _, err := probeSystemdScope("reck-pane-", found(""), scopeDenied); err == nil || !strings.Contains(err.Error(), "Access denied") {
		t.Fatalf("scope denied: err = %v", err)
	}
	s, err := probeSystemdScope("reck-test-pane-", found(""), scopeOK)
	if err != nil {
		t.Fatalf("probe: %v", err)
	}
	if s.run != "/usr/bin/systemd-run" || s.ctl != "/usr/bin/systemctl" || s.prefix != "reck-test-pane-" {
		t.Fatalf("scope = %+v", s)
	}
	if len(tried) != 1 || !regexp.MustCompile(`^/usr/bin/systemd-run reck-test-pane-probe-[0-9a-f]{8}\.scope$`).MatchString(tried[0]) {
		t.Fatalf("probe scope = %q", tried)
	}
}

func TestSystemdScopeProbeArgv(t *testing.T) {
	got := scopeProbeArgv("/usr/bin/systemd-run", "reck-test-pane-probe-0a1b2c3d.scope")
	want := []string{"/usr/bin/systemd-run", "--user", "--scope", "--quiet", "--collect",
		"--unit=reck-test-pane-probe-0a1b2c3d.scope", "--", "true"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("probe argv = %q", got)
	}
}

// fakeScopeProbe replaces the systemd probe for one test.
func fakeScopeProbe(t *testing.T, s *systemdScope, err error) *[]string {
	t.Helper()
	var prefixes []string
	old := probeScope
	probeScope = func(prefix string) (*systemdScope, error) {
		prefixes = append(prefixes, prefix)
		return s, err
	}
	t.Cleanup(func() { probeScope = old })
	return &prefixes
}

func TestEnablePaneHolders_scopes(t *testing.T) {
	restoreHolderHost(t)
	DisablePaneHolders()

	// Scopes not asked for (tests, the phase 2 behaviour): no probe.
	prefixes := fakeScopeProbe(t, &systemdScope{run: "/r", ctl: "/c", prefix: "reck-pane-"}, nil)
	if err := enablePaneHolders("linux", PaneHolderConfig{Bin: "/x/reck-pane-holder", Dir: "/x"}); err != nil {
		t.Fatal(err)
	}
	if len(*prefixes) != 0 {
		t.Fatal("probed systemd without Scopes")
	}
	if on, why := PaneHolderScopes(); on || why == "" {
		t.Fatalf("PaneHolderScopes = %v, %q; want off with a reason", on, why)
	}

	// Asked for and available: default prefix, scope on the host.
	if err := enablePaneHolders("linux", PaneHolderConfig{Bin: "/x/reck-pane-holder", Dir: "/x", Scopes: true}); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(*prefixes, []string{"reck-pane-"}) {
		t.Fatalf("probe prefixes = %q", *prefixes)
	}
	if on, _ := PaneHolderScopes(); !on {
		t.Fatal("scopes off although systemd is there")
	}
	if h := currentHolderHost().(*execHolderHost); h.scope == nil {
		t.Fatal("host has no scope")
	}

	// A custom prefix (tests use their own, never reck-pane-).
	*prefixes = nil
	if err := enablePaneHolders("linux", PaneHolderConfig{Bin: "/x/reck-pane-holder", Dir: "/x", Scopes: true, UnitPrefix: "reck-test-pane-"}); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(*prefixes, []string{"reck-test-pane-"}) {
		t.Fatalf("probe prefixes = %q", *prefixes)
	}

	// Asked for, not available: holders still on (direct children), with
	// the reason reported.
	fakeScopeProbe(t, nil, errors.New("no user bus"))
	if err := enablePaneHolders("linux", PaneHolderConfig{Bin: "/x/reck-pane-holder", Dir: "/x", Scopes: true}); err != nil {
		t.Fatalf("enable without systemd: %v", err)
	}
	if !PaneHoldersEnabled() {
		t.Fatal("holders off because systemd is missing")
	}
	on, why := PaneHolderScopes()
	if on || !strings.Contains(why, "no user bus") {
		t.Fatalf("PaneHolderScopes = %v, %q", on, why)
	}
	if h := currentHolderHost().(*execHolderHost); h.scope != nil {
		t.Fatal("host has a scope although the probe failed")
	}
}

func TestEnablePaneHolders_badUnitPrefix(t *testing.T) {
	restoreHolderHost(t)
	DisablePaneHolders()
	fakeScopeProbe(t, &systemdScope{run: "/r", ctl: "/c"}, nil)
	for _, p := range []string{"bad prefix ", "../x", "a/b"} {
		if err := enablePaneHolders("linux", PaneHolderConfig{Bin: "/x/h", Scopes: true, UnitPrefix: p}); err == nil {
			t.Errorf("unit prefix %q accepted", p)
		}
	}
}

// fakeSystemctl writes a systemctl stand-in that appends its argv to a log
// and exits with code.
func fakeSystemctl(t *testing.T, code int) (bin, logPath string) {
	t.Helper()
	dir := t.TempDir()
	logPath = filepath.Join(dir, "systemctl.log")
	bin = filepath.Join(dir, "systemctl")
	script := "#!/bin/sh\necho \"$*\" >> '" + logPath + "'\nexit " + strconv.Itoa(code) + "\n"
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return bin, logPath
}

func readLines(t *testing.T, path string) []string {
	t.Helper()
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	return strings.Split(strings.TrimRight(string(b), "\n"), "\n")
}

// A unit left behind by an earlier holder of the same pane (a job that
// escaped the chat's session keeps a scope alive) would make systemd-run
// fail with "unit already exists" and the wake with it. It is stopped
// first, but only when no holder listens on the pane's socket.
func TestSystemdScopeClearStale(t *testing.T) {
	ctl, logPath := fakeSystemctl(t, 5) // 5: "unit not loaded", ignored
	s := &systemdScope{run: "/r", ctl: ctl, prefix: "reck-test-pane-"}
	dir := shortTempDir(t)
	sock := filepath.Join(dir, "p_1.sock")

	s.clearStale("p_1", sock) // nothing there
	if got := readLines(t, logPath); !reflect.DeepEqual(got, []string{"--user stop reck-test-pane-p_1.scope"}) {
		t.Fatalf("systemctl calls = %q", got)
	}

	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			c.Close()
		}
	}()
	s.clearStale("p_1", sock) // a live holder: leave its scope alone
	if got := readLines(t, logPath); len(got) != 1 {
		t.Fatalf("stopped the scope of a live holder: %q", got)
	}
}
