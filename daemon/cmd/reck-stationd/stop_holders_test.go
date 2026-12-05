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

func TestStopPaneHoldersCmd_emptyDir(t *testing.T) {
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
