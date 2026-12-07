package orchestrator

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/rudie-verweij/reck-connect/daemon/internal/events"
	"github.com/rudie-verweij/reck-connect/proto"
)

func TestController_PermissionsDefaultsAndPersist(t *testing.T) {
	e := newFileEnv(t)
	info, err := e.ctl.Create("Ops")
	if err != nil {
		t.Fatal(err)
	}
	got, err := e.ctl.PermissionsOf(info.ID)
	if err != nil || !got.Allows(ActionSend) || got.Projects.Mode != ScopeAll {
		t.Fatalf("a new orchestrator allows everything: %+v %v", got, err)
	}
	p := DefaultPermissions()
	p.Actions.Send = false
	p.ExtraInstructions = "Only web."
	if err := e.ctl.SetPermissions(info.ID, p); err != nil {
		t.Fatal(err)
	}
	again, err := e.newController(t).PermissionsOf(info.ID)
	if err != nil || again.Allows(ActionSend) || again.ExtraInstructions != "Only web." {
		t.Fatalf("permissions must survive a restart: %+v %v", again, err)
	}
	if first, _ := e.ctl.PermissionsOf(FirstID); !first.Allows(ActionSend) {
		t.Fatal("the other orchestrators keep their own permissions")
	}
	st, err := os.Stat(filepath.Join(e.ctl.StateFolder(), registryFile))
	if err != nil || st.Mode().Perm() != 0o600 {
		t.Fatalf("orchestrators.json must be 0600: %v", err)
	}
	bad := DefaultPermissions()
	bad.Projects.Mode = "most"
	if err := e.ctl.SetPermissions(info.ID, bad); !errors.Is(err, ErrInvalidPermissions) {
		t.Fatalf("invalid permissions: %v", err)
	}
	if _, err := e.ctl.PermissionsOf("o-00000000"); !errors.Is(err, ErrUnknownOrchestrator) {
		t.Fatalf("unknown: %v", err)
	}
}

// The tools act under their own orchestrator's permissions, as the token
// decides; a change applies to the next call.
func TestController_ToolsFollowTheirOrchestrator(t *testing.T) {
	e := newEnv(t)
	info, _ := e.ctl.Create("Ops")
	p := DefaultPermissions()
	p.Actions.Read = false
	if err := e.ctl.SetPermissions(info.ID, p); err != nil {
		t.Fatal(err)
	}
	if _, err := e.ctl.ToolsFor(info.ID).ListProjects(ctx); err == nil {
		t.Fatal("the restricted orchestrator must be refused")
	}
	if _, err := e.ctl.ToolsFor(FirstID).ListProjects(ctx); err != nil {
		t.Fatalf("the first is not restricted: %v", err)
	}
	// Removed: its tools allow nothing.
	tools := e.ctl.ToolsFor(info.ID)
	if err := e.ctl.Remove(info.ID); err != nil {
		t.Fatal(err)
	}
	if tools.allow(ActionRead) == nil || tools.perms().AllowsProject("station", "p1") {
		t.Fatal("a removed orchestrator's tools must allow nothing")
	}
}

func TestController_ReportsOff_Dropped(t *testing.T) {
	e := newEnv(t)
	first, info, b := e.second(t, "Research")
	first.RecordEvent(events.Event{Kind: events.KindSessionStart, At: time.Now()})
	b.RecordEvent(events.Event{Kind: events.KindSessionStart, At: time.Now()})
	e.ctl.SetReportTiming(20*time.Millisecond, 20*time.Millisecond)
	p := DefaultPermissions()
	p.Reports = false
	if err := e.ctl.SetPermissions(info.ID, p); err != nil {
		t.Fatal(err)
	}
	e.ctl.Report(proto.ChatReport{Orchestrator: info.ID, OrchestratorMachine: "station", Project: "P1", ChatName: "muted", Outcome: "finished"})
	e.ctl.Report(proto.ChatReport{Orchestrator: FirstID, OrchestratorMachine: "station", Project: "P1", ChatName: "heard", Outcome: "finished"})
	waitOutput(t, first, "[reck report] P1 / heard")
	time.Sleep(200 * time.Millisecond)
	if hasReport(b, "[reck report] P1 / muted") {
		t.Fatal("an orchestrator with reports off must not get them")
	}
}

// Launch preferences and instructions apply at the next start, through
// the flag allow-list; the fixed flags, the own token and no DAEMON_TOKEN
// stay whatever they say.
func TestController_LaunchPrefsAtNextStart(t *testing.T) {
	e := newEnv(t)
	first, info, b := e.second(t, "Research")
	p := DefaultPermissions()
	p.Launch = proto.OrchestratorLaunchPrefs{Model: "opus", Effort: "high", RemoteControl: RemoteOff}
	p.ExtraInstructions = "Look after the web project."
	if err := e.ctl.SetPermissions(info.ID, p); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(waitOutput(t, b, "ENV:"), "--model opus") {
		t.Fatal("a running orchestrator is not changed until it starts again")
	}
	if err := e.ctl.RestartFor(info.ID); err != nil {
		t.Fatal(err)
	}
	b2, err := e.ctl.EnsureFor(info.ID, 80, 24, []string{"--remote-control", "--model", "sonnet"})
	if err != nil {
		t.Fatal(err)
	}
	out := waitOutput(t, b2, "ENV:")
	for _, want := range []string{"--dangerously-skip-permissions", "--mcp-config " + filepath.Join(e.ctl.Folder(), "mcp.json"),
		"--model opus", "--effort high", "Look after the web project.", "ENV:" + e.ctl.TokenFor(info.ID) + "|unset"} {
		if !strings.Contains(out, want) {
			t.Errorf("argv lacks %q: %s", want, out)
		}
	}
	if strings.Contains(out, "--remote-control") || strings.Contains(out, "sonnet") {
		t.Errorf("the overrides must replace the shared flags: %s", out)
	}
	// The first orchestrator is untouched by another's preferences.
	if fo := waitOutput(t, first, "ENV:"); strings.Contains(fo, "--model opus") || strings.Contains(fo, "Look after") {
		t.Errorf("the first orchestrator got another's launch preferences: %s", fo)
	}
}

func TestController_CloseKeepsEntryAndIsNotStarted(t *testing.T) {
	e := newEnv(t)
	_, info, b := e.second(t, "Research")
	sid, _ := b.CurrentSession()
	tok := e.ctl.TokenFor(info.ID)
	if err := e.ctl.Close(FirstID); !errors.Is(err, ErrFirstOrchestrator) {
		t.Fatalf("the first cannot be closed: %v", err)
	}
	if err := e.ctl.Close(info.ID); err != nil {
		t.Fatal(err)
	}
	b.WaitForExit(3 * time.Second)
	if _, ok := e.ctl.PaneFor(info.ID); ok {
		t.Fatal("a closed orchestrator has no pane")
	}
	got, ok := e.ctl.info(info.ID)
	if !ok || !got.Closed {
		t.Fatalf("a closed orchestrator stays listed, marked closed: %+v", got)
	}
	if e.ctl.TokenFor(info.ID) != tok {
		t.Fatal("closing keeps the credential")
	}
	// Not started again, now or after a daemon restart.
	before := e.startCount(t)
	e.ctl.autostartAll()
	ctl2 := e.newController(t)
	ctl2.autostartAll()
	if e.startCount(t) != before {
		t.Fatal("a closed orchestrator must not be started")
	}
	if l := ctl2.List(); len(l) != 2 || !l[1].Closed {
		t.Fatalf("closed must persist: %+v", l)
	}
	if _, err := e.ctl.EnsureFor(info.ID, 80, 24, nil); !errors.Is(err, ErrOrchestratorClosed) {
		t.Fatalf("opening a closed one needs Reopen: %v", err)
	}

	// Reopen resumes its conversation.
	if err := e.ctl.Reopen(info.ID); err != nil {
		t.Fatal(err)
	}
	p, err := e.ctl.EnsureFor(info.ID, 80, 24, nil)
	if err != nil {
		t.Fatal(err)
	}
	waitOutput(t, p, "ENV:")
	if again, _ := p.CurrentSession(); sid == "" || again != sid {
		t.Fatalf("reopen must resume the conversation: %q → %q", sid, again)
	}
	if got, _ := e.ctl.info(info.ID); got.Closed {
		t.Fatal("reopened: no longer closed")
	}
	if err := e.ctl.Reopen(FirstID); err != nil {
		t.Fatalf("reopening the first is a no-op: %v", err)
	}
}
