package pty

import (
	"testing"
	"time"
)

// Every orchestrator gets the reports of the turns it started, so a turn
// remembers which orchestrator submitted it, and on which machine that
// orchestrator runs (every daemon has a first orchestrator, "main").
func TestTurnOrigin_CarriesOrchestratorID(t *testing.T) {
	p := originPane(t)
	if err := p.Write([]byte("go\r")); err != nil {
		t.Fatal(err)
	}
	at := time.Now()
	ob := Sender{ID: "o-b", Machine: "station"}
	p.MarkOrchestratorTurn(at, ob)
	if got := p.LastTurn(); got.Origin != OriginOrchestrator || got.Orchestrator != ob || !got.At.Equal(at) {
		t.Fatalf("last turn = %+v, want %+v", got, ob)
	}
	if got := p.CurrentTurn(); got.Orchestrator != ob {
		t.Fatalf("running turn = %+v, want %+v", got, ob)
	}
	got, _ := p.FinishTurn()
	if got.Origin != OriginOrchestrator || got.Orchestrator != ob {
		t.Fatalf("ended turn = %+v, want %+v", got, ob)
	}
}

func TestTurnOrigin_UserTurnHasNoOrchestrator(t *testing.T) {
	p := originPane(t)
	p.MarkOrchestratorTurn(time.Now(), Sender{ID: "o-b", Machine: "station"})
	if err := p.Write([]byte("mine\r")); err != nil {
		t.Fatal(err)
	}
	if got := p.LastTurn(); got.Origin != OriginUser || got.Orchestrator != (Sender{}) {
		t.Fatalf("a user's turn must carry no orchestrator: %+v", got)
	}
}
