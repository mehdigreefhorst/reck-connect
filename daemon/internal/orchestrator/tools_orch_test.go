package orchestrator

import (
	"context"
	"strings"
	"testing"
)

func toolsOf(t *testing.T, c *Controller, id string) *Tools {
	t.Helper()
	inst, ok := c.instance(id)
	if !ok {
		t.Fatalf("no instance %s", id)
	}
	return inst.tools
}

// #283 round 2: the tools see which orchestrators are open, hidden or
// closed; only the main one may create one.
func TestOrchestratorTools(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	main := toolsOf(t, e.ctl, FirstID)
	out, err := main.CreateOrchestrator(ctx, "Session 6 Dec", "Today: #283")
	if err != nil {
		t.Fatal(err)
	}
	var sess Info
	for _, i := range e.ctl.List() {
		if i.Name == "Session 6 Dec" {
			sess = i
		}
	}
	if sess.ID == "" || !strings.Contains(out, sess.ID) {
		t.Fatalf("created %q, list %+v", out, e.ctl.List())
	}
	if err := e.ctl.SetHidden(FirstID, true); err != nil {
		t.Fatal(err)
	}
	list, err := main.ListOrchestrators(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"Orchestrator (main): hidden, you", "Session 6 Dec (" + sess.ID + "): open"} {
		if !strings.Contains(list, want) {
			t.Fatalf("list lacks %q:\n%s", want, list)
		}
	}
	other := toolsOf(t, e.ctl, sess.ID)
	if _, err := other.CreateOrchestrator(ctx, "Another", ""); err == nil || !strings.Contains(err.Error(), "only the main") {
		t.Fatalf("a session may not create one: %v", err)
	}
	if _, err := main.CreateOrchestrator(ctx, "Too much", strings.Repeat("x", MaxNotesChars+1)); err == nil {
		t.Fatal("notes over the limit are refused")
	}
	if n := len(e.ctl.List()); n != 2 {
		t.Fatalf("refused creates add nothing, have %d", n)
	}
}
