package chats_test

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/rudie-verweij/reck-connect/daemon/internal/chats"
	"github.com/rudie-verweij/reck-connect/daemon/internal/events"
	"github.com/rudie-verweij/reck-connect/daemon/internal/pty"
	"github.com/rudie-verweij/reck-connect/proto"
)

// #363: an interrupting task stops the running turn, as Esc does, and is
// then submitted as to an idle chat, with proof, as the task's own turn.
func TestSend_InterruptStopsTheTurnFirst(t *testing.T) {
	e := newSendEnv(t)
	p, id := e.pane(t, proto.PaneKindClaude)
	p.RecordEvent(ev(events.KindSessionStart))
	p.RecordEvent(ev(events.KindUserPrompt))
	agentTakesSubmits(t, p)
	o := pty.Sender{ID: "o-b", Machine: "station"}
	queued, err := chats.Send(e.mgr, e.lister, id, "stop and do this", chats.SendOptions{Orchestrator: o, Interrupt: true})
	if err != nil || queued {
		t.Fatalf("interrupt then send: queued=%v err=%v", queued, err)
	}
	if out := waitTail(t, p, "stop and do this"); !containsEscBeforePaste(out) {
		t.Fatalf("Esc must come before the paste: %q", out)
	}
	if got := p.LastTurn(); got.Origin != pty.OriginOrchestrator || got.Orchestrator != o {
		t.Fatalf("the task's turn = %+v", got)
	}
}

// Without the flag a working chat still gets it queued, as before.
func TestSend_NoInterruptByDefault(t *testing.T) {
	e := newSendEnv(t)
	p, id := e.pane(t, proto.PaneKindClaude)
	p.RecordEvent(ev(events.KindSessionStart))
	p.RecordEvent(ev(events.KindUserPrompt))
	if queued, err := chats.Send(e.mgr, e.lister, id, "more", chats.SendOptions{}); err != nil || !queued {
		t.Fatalf("queued=%v err=%v", queued, err)
	}
	if p.AgentState() != proto.AgentStateWorking {
		t.Fatal("the turn is not stopped")
	}
}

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

// containsEscBeforePaste: a lone Esc right before the paste, raw or as
// the terminal echoes it.
func containsEscBeforePaste(out string) bool {
	return strings.Contains(out, "\x1b\x1b[200~") || strings.Contains(out, "^[^[[200~")
}
