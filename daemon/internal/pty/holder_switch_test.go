package pty

import (
	"errors"
	"reflect"
	"runtime"
	"testing"
)

func TestParsePaneHolderMode(t *testing.T) {
	for in, want := range map[string]bool{"off": false, "on": true} {
		got, err := ParsePaneHolderMode(in)
		if err != nil || got != want {
			t.Errorf("ParsePaneHolderMode(%q) = %v, %v; want %v", in, got, err, want)
		}
	}
	for _, bad := range []string{"", "ON", "yes", "true", "1", "auto"} {
		if _, err := ParsePaneHolderMode(bad); err == nil {
			t.Errorf("ParsePaneHolderMode(%q) accepted", bad)
		}
	}
}

// Off is the default: nothing in the package turns holders on by itself.
func TestPaneHolders_offByDefault(t *testing.T) {
	if PaneHoldersEnabled() {
		t.Fatal("pane holders are on without anyone enabling them")
	}
}

// Decision 4: the Mac never starts a holder until the phase 8 check passes.
func TestEnablePaneHolders_refusedOnDarwin(t *testing.T) {
	t.Cleanup(DisablePaneHolders)
	err := enablePaneHolders("darwin", PaneHolderConfig{Bin: "/x/reck-pane-holder", Dir: "/x"})
	if !errors.Is(err, ErrPaneHolderRefusedOnDarwin) {
		t.Fatalf("err = %v, want ErrPaneHolderRefusedOnDarwin", err)
	}
	if PaneHoldersEnabled() {
		t.Fatal("holders enabled after a refusal")
	}
}

// The real call on this machine: refused when the test runs on a Mac.
func TestEnablePaneHolders_refusedOnThisMac(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("darwin only")
	}
	t.Cleanup(DisablePaneHolders)
	if err := EnablePaneHolders(PaneHolderConfig{Bin: "/x/reck-pane-holder", Dir: "/x"}); !errors.Is(err, ErrPaneHolderRefusedOnDarwin) {
		t.Fatalf("err = %v, want ErrPaneHolderRefusedOnDarwin", err)
	}
	if PaneHoldersEnabled() {
		t.Fatal("holders enabled on darwin")
	}
}

func TestEnablePaneHolders_linux(t *testing.T) {
	t.Cleanup(DisablePaneHolders)
	if err := enablePaneHolders("linux", PaneHolderConfig{Dir: "/x"}); err == nil {
		t.Fatal("enabled without a holder binary")
	}
	if err := enablePaneHolders("linux", PaneHolderConfig{Bin: "relative/holder", Dir: "/x"}); err == nil {
		t.Fatal("enabled with a relative holder path")
	}
	if err := enablePaneHolders("linux", PaneHolderConfig{Bin: "/x/reck-pane-holder", Dir: "/x"}); err != nil {
		t.Fatalf("enable: %v", err)
	}
	if !PaneHoldersEnabled() {
		t.Fatal("not enabled")
	}
	DisablePaneHolders()
	if PaneHoldersEnabled() {
		t.Fatal("still enabled after Disable")
	}
}

// Even if a holder host were somehow configured on a Mac, the exec host
// itself refuses to start a process there.
func TestExecHolderHost_refusesOnDarwin(t *testing.T) {
	h := &execHolderHost{goos: "darwin", bin: "/bin/sh", dir: t.TempDir()}
	if _, err := h.Start(holderStartRequest{PaneID: "p_1", Argv: []string{"true"}}); !errors.Is(err, ErrPaneHolderRefusedOnDarwin) {
		t.Fatalf("err = %v, want ErrPaneHolderRefusedOnDarwin", err)
	}
}

func TestHolderArgv(t *testing.T) {
	got := holderArgv("/opt/reck/reck-pane-holder", "/home/u/.reck/holders", holderStartRequest{
		PaneID: "p_0123456789ab", Argv: []string{"claude", "--resume", "abc", "--", "-x"},
		Dir: "/home/u/projects/a b", Cols: 132, Rows: 41,
	})
	want := []string{
		"/opt/reck/reck-pane-holder",
		"--id", "p_0123456789ab",
		"--dir", "/home/u/.reck/holders",
		"--cwd", "/home/u/projects/a b",
		"--cols", "132",
		"--rows", "41",
		"--",
		"claude", "--resume", "abc", "--", "-x",
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("holderArgv =\n%q\nwant\n%q", got, want)
	}
}
