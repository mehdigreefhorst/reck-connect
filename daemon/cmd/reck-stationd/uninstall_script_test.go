package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// The station uninstall (ops/uninstall-station-linux.sh) stops every pane
// holder (through their sockets, then their scopes) and removes the holder
// dir with its spools and logs (phase 6). It runs here in a temp HOME with
// systemctl and the daemon replaced by stubs that only record their
// arguments, so nothing real is stopped.

// uninstallFixture is a temp HOME with an installed station, and a stub
// dir that must come first on PATH.
type uninstallFixture struct {
	home, stubs, calls string
}

func newUninstallFixture(t *testing.T) uninstallFixture {
	t.Helper()
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("no bash")
	}
	f := uninstallFixture{home: t.TempDir(), stubs: t.TempDir()}
	f.calls = filepath.Join(f.home, "calls.log")
	bin := filepath.Join(f.home, ".local", "bin")
	for _, d := range []string{bin, filepath.Join(f.home, ".config", "systemd", "user"),
		filepath.Join(f.home, ".reck", "holders", "spool"), filepath.Join(f.home, ".config", "reck")} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	files := map[string]string{
		filepath.Join(f.home, ".reck", "holders", "p-1.log"):                         "log",
		filepath.Join(f.home, ".reck", "holders", "spool", "p-1.jsonl"):              "{}\n",
		filepath.Join(f.home, ".reck", "keep-me"):                                    "not ours to remove",
		filepath.Join(f.home, ".config", "systemd", "user", "reck-stationd.service"): "[Unit]\n",
		filepath.Join(f.home, ".config", "reck", "token"):                            "secret",
		filepath.Join(bin, "reck-pane-launcher"):                                     "x",
		filepath.Join(bin, "reck-pane-holder-0123456789ab"):                          "x",
	}
	for p, body := range files {
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink("reck-pane-holder-0123456789ab", filepath.Join(bin, "reck-pane-holder")); err != nil {
		t.Fatal(err)
	}
	// The installed daemon: records the subcommand it was asked to run.
	// The marker line stands in for the subcommand name in the real binary.
	writeStub(t, filepath.Join(bin, "reck-stationd"), "# knows stop-pane-holders\n"+`echo "reck-stationd $*" >> "$HOME/calls.log"`)
	// systemctl: records every call; the daemon unit reads as active and
	// enabled, everything else as not.
	writeStub(t, filepath.Join(f.stubs, "systemctl"), `echo "systemctl $*" >> "$HOME/calls.log"
case "$*" in
  *"is-active --quiet reck-stationd.service"*|*"is-enabled --quiet reck-stationd.service"*) exit 0;;
  *is-active*|*is-enabled*) exit 1;;
esac
exit 0`)
	return f
}

func writeStub(t *testing.T, path, body string) {
	t.Helper()
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+body+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
}

func (f uninstallFixture) run(t *testing.T, args ...string) string {
	t.Helper()
	script, err := filepath.Abs(filepath.Join("..", "..", "..", "ops", "uninstall-station-linux.sh"))
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("bash", append([]string{script}, args...)...)
	cmd.Env = []string{"HOME=" + f.home, "PATH=" + f.stubs + ":/usr/bin:/bin", "USER=test"}
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("uninstall %v: %v\n%s", args, err, out)
	}
	return string(out)
}

func (f uninstallFixture) callLog(t *testing.T) []string {
	t.Helper()
	b, err := os.ReadFile(f.calls)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	return strings.Split(strings.TrimSpace(string(b)), "\n")
}

func exists(p string) bool {
	_, err := os.Lstat(p)
	return err == nil
}

// --dry-run says what it would do and changes nothing: no unit stopped, no
// holder stopped, no file removed.
func TestUninstallStation_dryRunChangesNothing(t *testing.T) {
	f := newUninstallFixture(t)
	out := f.run(t, "--dry-run")
	for _, want := range []string{"stop-pane-holders", "reck-pane-*.scope", filepath.Join(f.home, ".reck", "holders")} {
		if !strings.Contains(out, want) {
			t.Errorf("dry-run output does not mention %q:\n%s", want, out)
		}
	}
	for _, c := range f.callLog(t) {
		if !strings.Contains(c, "is-active") && !strings.Contains(c, "is-enabled") {
			t.Errorf("dry-run ran %q", c)
		}
	}
	for _, p := range []string{
		filepath.Join(f.home, ".reck", "holders", "spool", "p-1.jsonl"),
		filepath.Join(f.home, ".reck", "holders", "p-1.log"),
		filepath.Join(f.home, ".local", "bin", "reck-stationd"),
		filepath.Join(f.home, ".local", "bin", "reck-pane-holder"),
		filepath.Join(f.home, ".config", "systemd", "user", "reck-stationd.service"),
	} {
		if !exists(p) {
			t.Errorf("dry-run removed %s", p)
		}
	}
}

// A real run (against the stubs): the daemon stops first, then every holder
// through its socket (the daemon binary, before it is removed), then any
// scope left; the holder dir goes with its spools and logs, nothing else
// under ~/.reck does, and config stays without --purge.
func TestUninstallStation_stopsHoldersAndRemovesTheirDir(t *testing.T) {
	f := newUninstallFixture(t)
	f.run(t)
	calls := f.callLog(t)
	idx := func(sub string) int {
		for i, c := range calls {
			if strings.Contains(c, sub) {
				return i
			}
		}
		return -1
	}
	stopDaemon := idx("systemctl --user stop reck-stationd.service")
	stopSockets := idx("reck-stationd stop-pane-holders")
	stopScopes := idx("systemctl --user stop reck-pane-*.scope")
	if stopDaemon < 0 || stopSockets < 0 || stopScopes < 0 {
		t.Fatalf("missing steps (daemon %d, sockets %d, scopes %d) in:\n%s", stopDaemon, stopSockets, stopScopes, strings.Join(calls, "\n"))
	}
	if !(stopDaemon < stopSockets && stopSockets < stopScopes) {
		t.Fatalf("order: daemon %d, sockets %d, scopes %d; want daemon < sockets < scopes:\n%s",
			stopDaemon, stopSockets, stopScopes, strings.Join(calls, "\n"))
	}
	if exists(filepath.Join(f.home, ".reck", "holders")) {
		t.Error("holder dir left")
	}
	if !exists(filepath.Join(f.home, ".reck", "keep-me")) {
		t.Error("removed more of ~/.reck than the holder dir")
	}
	for _, p := range []string{"reck-stationd", "reck-pane-launcher", "reck-pane-holder", "reck-pane-holder-0123456789ab"} {
		if exists(filepath.Join(f.home, ".local", "bin", p)) {
			t.Errorf("%s left", p)
		}
	}
	if !exists(filepath.Join(f.home, ".config", "reck", "token")) {
		t.Error("config removed without --purge")
	}
}

// Review: a daemon binary from before stop-pane-holders ignores the
// subcommand and would start a whole daemon (and block the uninstall), so
// the script runs it only when the binary knows it, and still stops the
// scopes and removes the dir. The daemon unit is stopped even when it does
// not read as active (a crash loop between restarts).
func TestUninstallStation_oldBinaryNotRunAndUnitAlwaysStopped(t *testing.T) {
	f := newUninstallFixture(t)
	writeStub(t, filepath.Join(f.home, ".local", "bin", "reck-stationd"), `echo "reck-stationd $*" >> "$HOME/calls.log"; sleep 30`)
	writeStub(t, filepath.Join(f.stubs, "systemctl"), `echo "systemctl $*" >> "$HOME/calls.log"
case "$*" in *is-active*|*is-enabled*) exit 3;; esac
exit 0`)
	f.run(t)
	log := strings.Join(f.callLog(t), "\n")
	if strings.Contains(log, "reck-stationd stop-pane-holders") {
		t.Fatalf("ran an old daemon binary with the subcommand:\n%s", log)
	}
	for _, want := range []string{"systemctl --user stop reck-stationd.service", "systemctl --user stop reck-pane-*.scope"} {
		if !strings.Contains(log, want) {
			t.Fatalf("missing %q:\n%s", want, log)
		}
	}
	if exists(filepath.Join(f.home, ".reck", "holders")) {
		t.Error("holder dir left")
	}
}
