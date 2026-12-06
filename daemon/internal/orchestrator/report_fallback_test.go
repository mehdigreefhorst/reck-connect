package orchestrator

import (
	"testing"

	"github.com/rudie-verweij/reck-connect/proto"
)

// #283: a report or request for a closed orchestrator goes to the first
// orchestrator, so nothing a chat says is lost when a work session ends.
// A deleted one's stay dropped (TestReport_UnknownOrRemovedOrchestratorIsDropped).
func TestRecipient_FallsBackToFirst(t *testing.T) {
	e := newEnv(t)
	info, err := e.ctl.Create("Session")
	if err != nil {
		t.Fatal(err)
	}
	rep := func(id string) proto.ChatReport {
		return proto.ChatReport{ChatID: "station|p1|s:1", Orchestrator: id, OrchestratorMachine: e.ctl.cfg.Machine}
	}
	if got, ok := e.ctl.recipient(rep(info.ID)); !ok || got != info.ID {
		t.Fatalf("open: %q %v", got, ok)
	}
	if err := e.ctl.Close(info.ID); err != nil {
		t.Fatal(err)
	}
	if got, ok := e.ctl.recipient(rep(info.ID)); !ok || got != FirstID {
		t.Fatalf("closed: want the first, got %q %v", got, ok)
	}
	other := rep(info.ID)
	other.OrchestratorMachine = "local:12345678"
	if _, ok := e.ctl.recipient(other); ok {
		t.Fatal("another machine's orchestrator is still not ours")
	}
}
