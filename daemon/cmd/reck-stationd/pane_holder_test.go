package main

import (
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"testing"

	"github.com/rudie-verweij/reck-connect/daemon/internal/agent"
	"github.com/rudie-verweij/reck-connect/daemon/internal/pty"
)

// testUnitPrefix keeps any scope a test makes (the enable-time probe)
// apart from the production reck-pane-* units.
const testUnitPrefix = "reck-test-pane-"

// Phase 6: with no --pane-holder flag (auto), holders are on for a Linux
// station and off everywhere else (macOS always, and a local daemon).
// An explicit value wins, so --pane-holder=off still turns them off.
func TestResolvePaneHolderMode(t *testing.T) {
	for _, tc := range []struct {
		flag, goos string
		mode       agent.DaemonMode
		want       string
	}{
		{"auto", "linux", agent.ModeStation, "on"},
		{"", "linux", agent.ModeStation, "on"},
		{"auto", "linux", agent.ModeLocal, "off"},
		{"auto", "darwin", agent.ModeStation, "off"},
		{"auto", "darwin", agent.ModeLocal, "off"},
		{"off", "linux", agent.ModeStation, "off"},
		{"on", "linux", agent.ModeStation, "on"},
		// Explicit "on" on a Mac is passed on, and refused by setup.
		{"on", "darwin", agent.ModeStation, "on"},
		{"yes", "linux", agent.ModeStation, "yes"},
	} {
		if got := resolvePaneHolderMode(tc.flag, tc.goos, tc.mode); got != tc.want {
			t.Errorf("resolvePaneHolderMode(%q, %s, %s) = %q, want %q", tc.flag, tc.goos, tc.mode, got, tc.want)
		}
	}
	if defaultPaneHolderMode != "auto" {
		t.Fatalf("flag default = %q, want auto", defaultPaneHolderMode)
	}
}

// The default (auto) on this OS, as a station: on for Linux, refused
// nowhere and never on for a Mac.
func TestSetupPaneHolders_defaultPerGOOS(t *testing.T) {
	t.Cleanup(pty.DisablePaneHolders)
	mode := resolvePaneHolderMode(defaultPaneHolderMode, runtime.GOOS, agent.ModeStation)
	on, err := setupPaneHolders(mode, fakeHolderBin(t), testUnitPrefix, "")
	switch runtime.GOOS {
	case "linux":
		if err != nil || !on || !pty.PaneHoldersEnabled() {
			t.Fatalf("linux default: on=%v err=%v enabled=%v; want on", on, err, pty.PaneHoldersEnabled())
		}
	default:
		if err != nil || on || pty.PaneHoldersEnabled() {
			t.Fatalf("%s default: on=%v err=%v enabled=%v; want off, no error", runtime.GOOS, on, err, pty.PaneHoldersEnabled())
		}
	}
}

// An explicit --pane-holder=off keeps holders off on every OS.
func TestSetupPaneHolders_explicitOff(t *testing.T) {
	t.Cleanup(pty.DisablePaneHolders)
	mode := resolvePaneHolderMode("off", runtime.GOOS, agent.ModeStation)
	on, err := setupPaneHolders(mode, fakeHolderBin(t), testUnitPrefix, "")
	if err != nil || on || pty.PaneHoldersEnabled() {
		t.Fatalf("off: on=%v err=%v enabled=%v; want off", on, err, pty.PaneHoldersEnabled())
	}
}

// No holder binary installed: enabling fails (the daemon then keeps
// today's daemon-held ptys) instead of every chat failing to start.
func TestSetupPaneHolders_missingBinaryRefused(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("linux only (refused on macOS before the binary is looked at)")
	}
	t.Cleanup(pty.DisablePaneHolders)
	missing := filepath.Join(t.TempDir(), "reck-pane-holder")
	on, err := setupPaneHolders("on", missing, testUnitPrefix, "")
	if err == nil || on || pty.PaneHoldersEnabled() {
		t.Fatalf("missing binary: on=%v err=%v enabled=%v; want refused", on, err, pty.PaneHoldersEnabled())
	}
	notExec := filepath.Join(t.TempDir(), "reck-pane-holder")
	if err := os.WriteFile(notExec, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if on, err := setupPaneHolders("on", notExec, testUnitPrefix, ""); err == nil || on {
		t.Fatalf("non-executable binary: on=%v err=%v; want refused", on, err)
	}
}

// fakeHolderBin is an executable file standing in for an installed holder
// (setup only checks that it is there).
func fakeHolderBin(t *testing.T) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "reck-pane-holder")
	if err := os.WriteFile(p, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestSetupPaneHolders_badValue(t *testing.T) {
	t.Cleanup(pty.DisablePaneHolders)
	if _, err := setupPaneHolders("yes", "/x", testUnitPrefix, ""); err == nil {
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
	on, err := setupPaneHolders("on", "/usr/local/bin/reck-pane-holder", testUnitPrefix, "")
	if err == nil || on || pty.PaneHoldersEnabled() {
		t.Fatalf("on=%v err=%v enabled=%v; want refused", on, err, pty.PaneHoldersEnabled())
	}
}

func TestSetupPaneHolders_onLinux(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("linux only")
	}
	t.Cleanup(pty.DisablePaneHolders)
	on, err := setupPaneHolders("on", fakeHolderBin(t), testUnitPrefix, "")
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

// Review M3: the switch can also come from RECK_PANE_HOLDER (the unit's
// ~/.config/reck/.env, which the installer keeps); an explicit flag wins.
// A bad env value is reported and ignored (auto), so a typo in .env can't
// keep the daemon from starting.
func TestPaneHolderSetting(t *testing.T) {
	for _, tc := range []struct {
		flagSet       bool
		flagVal, env  string
		want          string
		wantEnvIgnore bool
	}{
		{false, "auto", "", "auto", false},
		{false, "auto", "off", "off", false},
		{false, "auto", "on", "on", false},
		{false, "auto", "auto", "auto", false},
		{true, "on", "off", "on", false},
		{true, "off", "", "off", false},
		{false, "auto", "nope", "auto", true},
	} {
		got, ignored := paneHolderSetting(tc.flagSet, tc.flagVal, tc.env)
		if got != tc.want || (ignored != nil) != tc.wantEnvIgnore {
			t.Errorf("paneHolderSetting(%v, %q, %q) = %q, %v; want %q, ignored=%v", tc.flagSet, tc.flagVal, tc.env, got, ignored, tc.want, tc.wantEnvIgnore)
		}
	}
}

// Review M1: a failed enable (here: no holder binary) is not the switch
// off. On Linux the daemon still takes back the running holders (adopt
// only) and does NOT stop them; only an explicit off stops leftovers.
func TestConfigurePaneHolders_failedEnableAdoptsOnLinux(t *testing.T) {
	t.Cleanup(pty.DisablePaneHolders)
	missing := filepath.Join(t.TempDir(), "reck-pane-holder")
	plan, err := configurePaneHolders("on", missing, testUnitPrefix, "")
	if err != nil {
		t.Fatal(err)
	}
	if plan.stopLeftovers {
		t.Fatal("a failed enable stops the running holders")
	}
	switch runtime.GOOS {
	case "linux":
		degraded, why := pty.PaneHoldersDegraded()
		if !plan.reattach || plan.startsNew || plan.degraded == "" || !degraded || why == "" || pty.PaneHoldersEnabled() {
			t.Fatalf("plan = %+v, degraded=%v (%q), enabled=%v; want adopt only", plan, degraded, why, pty.PaneHoldersEnabled())
		}
	default: // the Mac never has holders: nothing to take back
		if plan.reattach || plan.startsNew {
			t.Fatalf("plan = %+v on %s", plan, runtime.GOOS)
		}
	}
}

func TestConfigurePaneHolders_explicitOffStopsLeftovers(t *testing.T) {
	t.Cleanup(pty.DisablePaneHolders)
	plan, err := configurePaneHolders("off", fakeHolderBin(t), testUnitPrefix, "")
	if err != nil || !plan.stopLeftovers || plan.reattach || plan.startsNew {
		t.Fatalf("plan = %+v, err %v; want stop leftovers", plan, err)
	}
	if _, err := configurePaneHolders("yes", fakeHolderBin(t), testUnitPrefix, ""); err == nil {
		t.Fatal("bad value accepted")
	}
}

func TestConfigurePaneHolders_onLinuxStartsNew(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("linux only")
	}
	t.Cleanup(pty.DisablePaneHolders)
	plan, err := configurePaneHolders("on", fakeHolderBin(t), testUnitPrefix, "")
	if err != nil || !plan.reattach || !plan.startsNew || plan.degraded != "" || plan.stopLeftovers {
		t.Fatalf("plan = %+v, err %v", plan, err)
	}
}
