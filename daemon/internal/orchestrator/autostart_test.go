package orchestrator

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestEnsure_PaneIsKeepAwake(t *testing.T) {
	e := newEnv(t)
	first, err := e.ctl.Ensure(80, 24)
	if err != nil {
		t.Fatal(err)
	}
	sid, _ := first.CurrentSession()
	waitOutput(t, first, "ENV:")
	if !e.mgr.PaneKeepAwake(first) {
		t.Error("a fresh orchestrator pane must be keep-awake")
	}
	e.writeTranscript(t, e.ctl, sid)
	if err := e.ctl.Restart(); err != nil {
		t.Fatal(err)
	}
	second, err := e.ctl.Ensure(80, 24)
	if err != nil {
		t.Fatal(err)
	}
	waitOutput(t, second, "--resume")
	if !e.mgr.PaneKeepAwake(second) {
		t.Error("a resumed orchestrator pane must be keep-awake")
	}
}

func TestEnsureWith_RemembersAppExtras(t *testing.T) {
	e := newEnv(t)
	if _, err := e.ctl.EnsureWith(80, 24, []string{"--chrome", "--remote-control"}); err != nil {
		t.Fatal(err)
	}
	if got := e.ctl.Settings().LastAppExtras; !slices.Equal(got, []string{"--chrome", "--remote-control"}) {
		t.Fatalf("last app extras = %q", got)
	}
	// A PUT from the settings page keeps them.
	if err := e.ctl.SetSettings(Settings{UsePaneDefaults: true, Prompt: "p"}); err != nil {
		t.Fatal(err)
	}
	if got := e.newController(t).Settings().LastAppExtras; !slices.Equal(got, []string{"--chrome", "--remote-control"}) {
		t.Fatalf("persisted last app extras = %q", got)
	}
}

func TestAutostart_UsesLastAppExtras(t *testing.T) {
	e := newEnv(t)
	first, err := e.ctl.EnsureWith(80, 24, []string{"--chrome"})
	if err != nil {
		t.Fatal(err)
	}
	sid, _ := first.CurrentSession()
	waitOutput(t, first, "ENV:")
	e.writeTranscript(t, e.ctl, sid)
	if err := e.ctl.Restart(); err != nil {
		t.Fatal(err)
	}
	p, err := e.ctl.Autostart()
	if err != nil || p == nil {
		t.Fatalf("autostart: %v %v", p, err)
	}
	out := waitOutput(t, p, "ENV:")
	if !strings.Contains(out, "--chrome") || !strings.Contains(out, "--resume "+sid) {
		t.Errorf("autostart must resume with the app's last flags: %s", out)
	}
	if !e.mgr.PaneKeepAwake(p) {
		t.Error("autostarted pane must be keep-awake")
	}
}

func TestAutostart_DefaultsToRemoteControlBeforeTheAppSentFlags(t *testing.T) {
	e := newEnv(t)
	first, err := e.ctl.Ensure(80, 24)
	if err != nil {
		t.Fatal(err)
	}
	sid, _ := first.CurrentSession()
	waitOutput(t, first, "ENV:")
	e.writeTranscript(t, e.ctl, sid)
	if err := e.ctl.Restart(); err != nil {
		t.Fatal(err)
	}
	// Settings from before the app's flags were remembered.
	if err := os.WriteFile(filepath.Join(e.ctl.Folder(), settingsFile), []byte(`{"use_pane_defaults":true}`), 0o600); err != nil {
		t.Fatal(err)
	}
	c := e.newController(t)
	p, err := c.Autostart()
	if err != nil || p == nil {
		t.Fatalf("autostart: %v %v", p, err)
	}
	out := waitOutput(t, p, "ENV:")
	if !strings.Contains(out, "--remote-control") || !strings.Contains(out, "--resume "+sid) {
		t.Errorf("want --remote-control and the old session: %s", out)
	}
}

func TestAutostart_NotOnADaemonThatNeverRanOne(t *testing.T) {
	e := newEnv(t)
	p, err := e.ctl.Autostart()
	if err != nil || p != nil {
		t.Fatalf("autostart on a fresh daemon: %v %v", p, err)
	}
	if e.startCount(t) != 0 {
		t.Error("no process may start")
	}
}

func TestRun_StartsTheOrchestratorAgainWhenItsProcessIsGone(t *testing.T) {
	e := newEnv(t)
	e.ctl.SetStartTiming(100*time.Millisecond, time.Hour)
	first, err := e.ctl.EnsureWith(80, 24, []string{"--remote-control"})
	if err != nil {
		t.Fatal(err)
	}
	waitOutput(t, first, "ENV:")
	time.Sleep(300 * time.Millisecond) // past the early-exit window: a healthy start
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go e.ctl.Run(ctx)
	first.Kill()
	first.WaitForExit(2 * time.Second)
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if p, ok := e.ctl.Pane(); ok && p.ID != first.ID {
			out := waitOutput(t, p, "ENV:")
			if !strings.Contains(out, "--remote-control") {
				t.Errorf("restarted without the app's flags: %s", out)
			}
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("the daemon did not start the orchestrator again")
}
