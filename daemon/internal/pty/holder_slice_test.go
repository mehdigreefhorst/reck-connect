package pty

import (
	"errors"
	"reflect"
	"testing"
)

// New holder scopes start in the chats slice (phase 7).
func TestSystemdScopeWrap_slice(t *testing.T) {
	s := &systemdScope{run: "/usr/bin/systemd-run", ctl: "/usr/bin/systemctl", prefix: "reck-pane-", slice: "reck-chats.slice"}
	got := s.wrap("p_0123", []string{"/h/holder", "--", "claude"})
	want := []string{
		"/usr/bin/systemd-run",
		"--user", "--scope", "--quiet", "--collect",
		"--unit=reck-pane-p_0123.scope",
		"--property=TimeoutStopSec=5",
		"--slice=reck-chats.slice",
		"--",
		"/h/holder", "--", "claude",
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("wrap =\n%q\nwant\n%q", got, want)
	}
	// The unit name, which reattach and the stop path look for, is the
	// same in or out of the slice.
	if u := s.unit("p_0123"); u != "reck-pane-p_0123.scope" {
		t.Fatalf("unit = %q", u)
	}
}

func fakeSliceProbe(t *testing.T, err error) *[]string {
	t.Helper()
	var asked []string
	old := probeSlice
	probeSlice = func(_ *systemdScope, slice string) error {
		asked = append(asked, slice)
		return err
	}
	t.Cleanup(func() { probeSlice = old })
	return &asked
}

func TestEnablePaneHolders_slice(t *testing.T) {
	restoreHolderHost(t)
	DisablePaneHolders()
	cfg := PaneHolderConfig{Bin: "/x/reck-pane-holder", Dir: "/x", Scopes: true, Slice: "reck-test-chats.slice"}

	// The slice works: new scopes start in it.
	fakeScopeProbe(t, &systemdScope{run: "/r", ctl: "/c", prefix: "reck-pane-"}, nil)
	asked := fakeSliceProbe(t, nil)
	if err := enablePaneHolders("linux", cfg); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(*asked, []string{"reck-test-chats.slice"}) {
		t.Fatalf("slice probes = %q", *asked)
	}
	if h := currentHolderHost().(*execHolderHost); h.scope == nil || h.scope.slice != "reck-test-chats.slice" {
		t.Fatalf("scope = %+v, want the slice set", h.scope)
	}

	// It does not: scopes start as before, holders are still on.
	fakeScopeProbe(t, &systemdScope{run: "/r", ctl: "/c", prefix: "reck-pane-"}, nil)
	fakeSliceProbe(t, errors.New("Access denied"))
	if err := enablePaneHolders("linux", cfg); err != nil {
		t.Fatal(err)
	}
	h := currentHolderHost().(*execHolderHost)
	if h.scope == nil || h.scope.slice != "" {
		t.Fatalf("scope = %+v, want scopes on without the slice", h.scope)
	}
	if on, _ := PaneHolderScopes(); !on {
		t.Fatal("a slice failure turned scopes off")
	}

	// No slice asked for: no probe.
	fakeScopeProbe(t, &systemdScope{run: "/r", ctl: "/c", prefix: "reck-pane-"}, nil)
	asked = fakeSliceProbe(t, nil)
	cfg.Slice = ""
	if err := enablePaneHolders("linux", cfg); err != nil {
		t.Fatal(err)
	}
	if len(*asked) != 0 {
		t.Fatal("probed a slice nobody asked for")
	}

	// A bad name is refused.
	cfg.Slice = "../evil.slice"
	if err := enablePaneHolders("linux", cfg); err == nil {
		t.Fatal("bad slice name accepted")
	}
}

func TestCheckHolderSlice(t *testing.T) {
	for _, ok := range []string{"", "reck-chats.slice", "reck-test-chats.slice"} {
		if err := CheckHolderSlice(ok); err != nil {
			t.Errorf("%q: %v", ok, err)
		}
	}
	for _, bad := range []string{"reck-chats", "a/b.slice", "../x.slice", ".slice", "x y.slice", "-x.slice"} {
		if err := CheckHolderSlice(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}
