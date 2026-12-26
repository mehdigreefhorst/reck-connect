package pty

import (
	"testing"
	"time"
)

// #363: a notice the daemon typed in is nobody's turn, not the user's,
// and it leaves the chat's orchestrator alone.
func TestMarkSystemTurn_TheTypedNoticeIsNobodys(t *testing.T) {
	p := originPane(t)
	o1 := Sender{ID: "o1", Machine: "station"}
	p.MarkOrchestratorTurn(time.Now(), o1)
	p.FinishTurn()
	if err := p.Write([]byte("notice\r")); err != nil {
		t.Fatal(err)
	}
	p.MarkSystemTurn(time.Now())
	if o, _ := p.TurnOrigin(); o != OriginOrchestrator {
		t.Fatalf("the last submit stays the orchestrator's, got %v", o)
	}
	if turn, _ := p.FinishTurn(); turn.Origin != OriginNone {
		t.Fatalf("the ended turn = %v, want OriginNone", turn.Origin)
	}
	if got, _ := p.LastOrchestrator(); got != o1 {
		t.Fatalf("attachment = %v, want o1 kept", got)
	}
}

// #363: attach_chat attaches a chat without a message.
func TestAttach_SetsTheChatsOrchestrator(t *testing.T) {
	p := originPane(t)
	o2 := Sender{ID: "o2", Machine: "station"}
	at := time.Now()
	p.Attach(o2, at)
	if got, when := p.LastOrchestrator(); got != o2 || !when.Equal(at) {
		t.Fatalf("attachment = %v %v, want o2 at %v", got, when, at)
	}
	if o, _ := p.TurnOrigin(); o != OriginNone {
		t.Fatalf("attaching starts no turn: origin %v", o)
	}
}

// A notice typed in after the user's own prompt leaves "the user typed
// last" as it was, so the user's background work is not handed back.
func TestMarkSystemTurn_KeepsTheUsersLastSubmit(t *testing.T) {
	p := originPane(t)
	if err := p.Write([]byte("my own prompt\r")); err != nil {
		t.Fatal(err)
	}
	if err := p.Write([]byte("notice\r")); err != nil {
		t.Fatal(err)
	}
	p.MarkSystemTurn(time.Now())
	if got := p.LastTurn(); got.Origin != OriginUser {
		t.Fatalf("the last submit is still the user's: %v", got.Origin)
	}
}
