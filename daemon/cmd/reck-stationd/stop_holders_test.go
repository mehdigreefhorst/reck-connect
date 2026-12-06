package main

import (
	"bytes"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// `reck-stationd stop-pane-holders` is what the uninstall runs to stop every
// holder through its socket (the daemon is already stopped by then).

// noDaemon makes the "is the daemon running?" check answer no.
func noDaemon(t *testing.T) {
	t.Helper()
	prev := daemonRunningCheck
	daemonRunningCheck = func(unit, addr string) (bool, string) { return false, "" }
	t.Cleanup(func() { daemonRunningCheck = prev })
}

// Review L2: with the daemon running, stopping its holders behind its back
// is refused unless --force.
func TestStopPaneHoldersCmd_refusedWhileTheDaemonRuns(t *testing.T) {
	prev := daemonRunningCheck
	daemonRunningCheck = func(unit, addr string) (bool, string) { return true, "unit " + unit + " is active" }
	t.Cleanup(func() { daemonRunningCheck = prev })
	dir := filepath.Join(t.TempDir(), "holders")
	var out bytes.Buffer
	if code := runStopPaneHolders([]string{"--dir", dir, "--unit-prefix", testUnitPrefix}, &out); code != 3 {
		t.Fatalf("exit %d, want 3 (refused): %s", code, out.String())
	}
	if !strings.Contains(out.String(), "--force") {
		t.Fatalf("refusal does not mention --force: %q", out.String())
	}
	out.Reset()
	if code := runStopPaneHolders([]string{"--force", "--dir", dir, "--unit-prefix", testUnitPrefix}, &out); code != 0 {
		t.Fatalf("--force: exit %d: %s", code, out.String())
	}
}

// The real check: a port that answers counts as a running daemon.
func TestDaemonRunning_portAnswers(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	if up, why := daemonRunning("reck-test-nonexistent.service", ln.Addr().String()); !up || why == "" {
		t.Fatalf("listening port: up=%v %q", up, why)
	}
	addr := ln.Addr().String()
	ln.Close()
	if up, _ := daemonRunning("reck-test-nonexistent.service", addr); up {
		t.Fatal("closed port counts as running")
	}
}

func TestStopPaneHoldersCmd_emptyDir(t *testing.T) {
	noDaemon(t)
	dir := filepath.Join(t.TempDir(), "holders")
	var out bytes.Buffer
	if code := runStopPaneHolders([]string{"--dir", dir, "--unit-prefix", testUnitPrefix}, &out); code != 0 {
		t.Fatalf("exit %d: %s", code, out.String())
	}
	if !strings.Contains(out.String(), "stopped 0") {
		t.Fatalf("output = %q", out.String())
	}
}

func TestStopPaneHoldersCmd_badFlag(t *testing.T) {
	noDaemon(t)
	var out bytes.Buffer
	if code := runStopPaneHolders([]string{"--nope"}, &out); code != 2 {
		t.Fatalf("exit %d, want 2", code)
	}
	if code := runStopPaneHolders([]string{"--unit-prefix", "bad prefix!"}, &out); code != 2 {
		t.Fatalf("bad prefix: exit %d, want 2", code)
	}
}

// A socket nobody listens on is removed (Linux: the only OS holders run on).
func TestStopPaneHoldersCmd_removesStaleSocket(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("holders run on Linux only")
	}
	noDaemon(t)
	dir, err := os.MkdirTemp("", "rsh")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	sock := filepath.Join(dir, "p-stale.sock")
	ln, err := net.ListenUnix("unix", &net.UnixAddr{Name: sock, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	ln.SetUnlinkOnClose(false)
	ln.Close()
	var out bytes.Buffer
	if code := runStopPaneHolders([]string{"--dir", dir, "--unit-prefix", testUnitPrefix}, &out); code != 0 {
		t.Fatalf("exit %d: %s", code, out.String())
	}
	if _, err := os.Lstat(sock); !os.IsNotExist(err) {
		t.Fatalf("stale socket left: %v", err)
	}
	if !strings.Contains(out.String(), "stale 1") {
		t.Fatalf("output = %q", out.String())
	}
}

// Review L2: a holder that could not be stopped (here: a socket that
// accepts but never says hello) makes the command fail, so a script sees it.
func TestStopPaneHoldersCmd_failsWhenAHolderIsLeft(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("holders run on Linux only")
	}
	noDaemon(t)
	dir, err := os.MkdirTemp("", "rsh")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	ln, err := net.ListenUnix("unix", &net.UnixAddr{Name: filepath.Join(dir, "p-mute.sock"), Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	var out bytes.Buffer
	if code := runStopPaneHolders([]string{"--dir", dir, "--unit-prefix", testUnitPrefix}, &out); code != 1 {
		t.Fatalf("exit %d, want 1: %s", code, out.String())
	}
	if !strings.Contains(out.String(), "unreachable 1") {
		t.Fatalf("output = %q", out.String())
	}
}
