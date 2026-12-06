package pty

import (
	"testing"
	"time"
)

// A turn no submit started (an inbox notice, a task's notification)
// belongs to nobody, not to the last orchestrator turn (#280, review C2).
func TestFinishTurn_WithoutASubmitIsNobodys(t *testing.T) {
	p := originPane(t)
	orch := Sender{ID: "main", Machine: "station"}
	if err := p.Write([]byte("do it\r")); err != nil {
		t.Fatal(err)
	}
	p.MarkOrchestratorTurn(time.Now(), orch)
	if turn, _ := p.FinishTurn(); turn.Origin != OriginOrchestrator {
		t.Fatalf("the orchestrator's turn: %v", turn.Origin)
	}
	// Then a notice starts a turn: no submit.
	turn, next := p.FinishTurn()
	if turn.Origin != OriginNone || next || turn.Orchestrator != (Sender{}) {
		t.Fatalf("a turn with no submit: %+v next=%v", turn, next)
	}
}

// The pane remembers the last orchestrator that worked in it; the user's
// prompts do not clear it.
func TestLastOrchestrator_SurvivesUserPrompts(t *testing.T) {
	p := originPane(t)
	if o, _ := p.LastOrchestrator(); o != (Sender{}) {
		t.Fatalf("fresh pane: %+v", o)
	}
	orch := Sender{ID: "o-12345678", Machine: "station"}
	at := time.Now()
	_ = p.Write([]byte("x\r"))
	p.MarkOrchestratorTurn(at, orch)
	_ = p.Write([]byte("my own prompt\r"))
	if o, when := p.LastOrchestrator(); o != orch || !when.Equal(at) {
		t.Fatalf("last orchestrator: %+v %v", o, when)
	}
}
