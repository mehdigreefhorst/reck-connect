package pty

import (
	"testing"
	"time"
)

func TestTypedBy_MatchesTheSendByText(t *testing.T) {
	p := &Pane{}
	at := time.Date(2026, 12, 7, 9, 0, 0, 0, time.UTC)
	p.NoteTyped("first from the orchestrator", "orchestrator:main", at)
	p.NoteTyped("an inbox notice", "system", at.Add(time.Second))
	if got, ok := p.TypedBy("  an inbox notice\n", at.Add(3*time.Second)); !ok || got != "system" {
		t.Fatalf("TypedBy = %q %v", got, ok)
	}
	if _, ok := p.TypedBy("an inbox notice", at.Add(4*time.Second)); ok {
		t.Fatal("a send matched twice")
	}
	if got, ok := p.TypedBy("first from the orchestrator", at.Add(5*time.Second)); !ok || got != "orchestrator:main" {
		t.Fatalf("queued send: %q %v", got, ok)
	}
	if _, ok := p.TypedBy("typed by the user", at.Add(6*time.Second)); ok {
		t.Fatal("the user's prompt matched a send")
	}
	p.NoteTyped("late", "system", at)
	if _, ok := p.TypedBy("late", at.Add(typedWindow+time.Second)); ok {
		t.Fatal("a send older than the window matched")
	}
	for i := 0; i < 2*maxTyped; i++ {
		p.NoteTyped("x", "system", at)
	}
	if len(p.typed) > maxTyped {
		t.Fatalf("typed = %d", len(p.typed))
	}
}
