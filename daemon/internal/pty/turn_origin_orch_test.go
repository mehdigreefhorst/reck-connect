package pty

import (
	"testing"
	"time"
)

// Every orchestrator gets the reports of the turns it started, so a turn
// remembers which orchestrator submitted it.
func TestTurnOrigin_CarriesOrchestratorID(t *testing.T) {
	p := originPane(t)
	if err := p.Write([]byte("go\r")); err != nil {
		t.Fatal(err)
	}
	at := time.Now()
	p.MarkOrchestratorTurn(at, "o-b")
	if got := p.LastTurn(); got.Origin != OriginOrchestrator || got.Orchestrator != "o-b" || !got.At.Equal(at) {
		t.Fatalf("last turn = %+v, want orchestrator o-b", got)
	}
	if got := p.CurrentTurn(); got.Orchestrator != "o-b" {
		t.Fatalf("running turn = %+v, want orchestrator o-b", got)
	}
	got, _ := p.FinishTurn()
	if got.Origin != OriginOrchestrator || got.Orchestrator != "o-b" {
		t.Fatalf("ended turn = %+v, want orchestrator o-b", got)
	}
}

func TestTurnOrigin_UserTurnHasNoOrchestrator(t *testing.T) {
	p := originPane(t)
	p.MarkOrchestratorTurn(time.Now(), "o-b")
	if err := p.Write([]byte("mine\r")); err != nil {
		t.Fatal(err)
	}
	if got := p.LastTurn(); got.Origin != OriginUser || got.Orchestrator != "" {
		t.Fatalf("a user's turn must carry no orchestrator: %+v", got)
	}
}
