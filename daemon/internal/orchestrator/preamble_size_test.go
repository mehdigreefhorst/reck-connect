package orchestrator

import (
	"errors"
	"strings"
	"testing"

	"github.com/rudie-verweij/reck-connect/daemon/internal/agent"
)

// roomLeft is how many bytes a role prompt alone may have: the limit less
// the baseline and one separator.
func roomLeft(t *testing.T, c *Controller) int {
	t.Helper()
	got, err := c.cfg.Manager.ComposedPreambleWith(ProjectID, "", "x")
	if err != nil {
		t.Fatal(err)
	}
	return agent.MaxPreambleBytes - len(got) + 1
}

// Extra instructions that would make the system prompt too long to
// launch with are refused when saved, with a message that says so,
// rather than failing at the next start.
func TestSetPermissions_RefusesPromptTooLongToLaunch(t *testing.T) {
	e := newEnv(t)
	info, err := e.ctl.Create("Ops")
	if err != nil {
		t.Fatal(err)
	}
	if err := e.ctl.SetSettings(Settings{UsePaneDefaults: true, Prompt: strings.Repeat("r", roomLeft(t, e.ctl)-600)}); err != nil {
		t.Fatal(err)
	}
	p := DefaultPermissions()
	p.ExtraInstructions = strings.Repeat("x", 100)
	if err := e.ctl.SetPermissions(info.ID, p); err != nil {
		t.Fatalf("fits: %v", err)
	}
	p.ExtraInstructions = strings.Repeat("x", 1000)
	err = e.ctl.SetPermissions(info.ID, p)
	if !errors.Is(err, ErrInvalidPermissions) || !strings.Contains(err.Error(), "too long") {
		t.Fatalf("want a too-long refusal, got %v", err)
	}
	if got, _ := e.ctl.PermissionsOf(info.ID); len(got.ExtraInstructions) != 100 {
		t.Fatal("a refused save changes nothing")
	}
}

// The same holds the other way round: a role prompt that leaves no room
// for an orchestrator's extra instructions is refused.
func TestSetSettings_RefusesPromptTooLongForAnOrchestrator(t *testing.T) {
	e := newEnv(t)
	info, err := e.ctl.Create("Ops")
	if err != nil {
		t.Fatal(err)
	}
	p := DefaultPermissions()
	p.ExtraInstructions = strings.Repeat("x", 2000)
	if err := e.ctl.SetPermissions(info.ID, p); err != nil {
		t.Fatal(err)
	}
	room := roomLeft(t, e.ctl)
	err = e.ctl.SetSettings(Settings{UsePaneDefaults: true, Prompt: strings.Repeat("r", room-500)})
	if err == nil || !strings.Contains(err.Error(), "too long") || !strings.Contains(err.Error(), "Ops") {
		t.Fatalf("want a too-long refusal naming the orchestrator, got %v", err)
	}
}
