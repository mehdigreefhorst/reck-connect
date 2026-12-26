package chats_test

import (
	"errors"
	"testing"
	"time"

	"github.com/rudie-verweij/reck-connect/daemon/internal/chats"
	"github.com/rudie-verweij/reck-connect/daemon/internal/events"
	"github.com/rudie-verweij/reck-connect/daemon/internal/pty"
	"github.com/rudie-verweij/reck-connect/proto"
)

// A task the chat never shows it took still attaches the chat: if the
// user presses Enter on it, its requests go to that orchestrator.
func TestSend_NotSubmittedStillAttaches(t *testing.T) {
	e := newSendEnv(t)
	p, id := e.pane(t, proto.PaneKindClaude)
	p.RecordEvent(ev(events.KindSessionStart))
	o := pty.Sender{ID: "o-b", Machine: "station"}
	opts := chats.SendOptions{SubmitBudget: 200 * time.Millisecond, Orchestrator: o}
	if _, err := chats.Send(e.mgr, e.lister, id, "never taken", opts); !errors.Is(err, chats.ErrNotSubmitted) {
		t.Fatalf("want ErrNotSubmitted, got %v", err)
	}
	if got, _ := p.LastOrchestrator(); got != o {
		t.Fatalf("attachment = %+v, want o-b", got)
	}
}

// chats.Attach attaches without typing anything.
func TestAttach_TypesNothing(t *testing.T) {
	e := newSendEnv(t)
	p, id := e.pane(t, proto.PaneKindClaude)
	o := pty.Sender{ID: "o-c", Machine: "station"}
	if err := chats.Attach(e.mgr, e.lister, id, o); err != nil {
		t.Fatal(err)
	}
	if got, _ := p.LastOrchestrator(); got != o {
		t.Fatalf("attachment = %+v", got)
	}
	if err := chats.Attach(e.mgr, e.lister, "station|p1|s:nope", o); err == nil {
		t.Fatal("an unknown chat cannot be attached")
	}
}
