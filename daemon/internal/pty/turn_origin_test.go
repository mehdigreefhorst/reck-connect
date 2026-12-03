package pty

import (
	"testing"
	"time"

	"github.com/rudie-verweij/reck-connect/proto"
)

func originPane(t *testing.T) *Pane {
	t.Helper()
	e := newHibEnv(t)
	p, err := e.mgr.CreatePane("p1", proto.PaneKindClaude, 80, 24)
	if err != nil {
		t.Fatal(err)
	}
	if o, _ := p.TurnOrigin(); o != OriginNone {
		t.Fatalf("a fresh pane's origin = %v, want OriginNone", o)
	}
	return p
}

func TestTurnOrigin_UserSubmit(t *testing.T) {
	p := originPane(t)
	before := time.Now()
	if err := p.Write([]byte("hi\r")); err != nil {
		t.Fatal(err)
	}
	o, at := p.TurnOrigin()
	if o != OriginUser {
		t.Fatalf("origin = %v, want OriginUser", o)
	}
	if at.Before(before) {
		t.Fatalf("origin time %v before the write %v", at, before)
	}
}

func TestTurnOrigin_UserSubmitAfterOrchestrator(t *testing.T) {
	p := originPane(t)
	t0 := time.Now()
	p.MarkOrchestratorTurn(t0)
	if o, at := p.TurnOrigin(); o != OriginOrchestrator || !at.Equal(t0) {
		t.Fatalf("after mark: %v %v", o, at)
	}
	if err := p.Write([]byte("x\r")); err != nil {
		t.Fatal(err)
	}
	if o, _ := p.TurnOrigin(); o != OriginUser {
		t.Fatalf("origin = %v, want OriginUser: the user's own turn follows", o)
	}
}

func TestTurnOrigin_TypingWithoutSubmitKeepsOrigin(t *testing.T) {
	p := originPane(t)
	p.MarkOrchestratorTurn(time.Now())
	if err := p.Write([]byte("abc")); err != nil {
		t.Fatal(err)
	}
	if o, _ := p.TurnOrigin(); o != OriginOrchestrator {
		t.Fatalf("origin = %v, want OriginOrchestrator", o)
	}
	// Terminal chatter and a bare Enter on an empty line are not a prompt.
	if err := p.Write([]byte("\x03\x1b[I\r")); err != nil {
		t.Fatal(err)
	}
	if o, _ := p.TurnOrigin(); o != OriginOrchestrator {
		t.Fatalf("origin = %v after chatter, want OriginOrchestrator", o)
	}
}

func TestTurnOrigin_QueuedSubmitOfASleepingPaneStaysOrchestrator(t *testing.T) {
	setWakeFlushTimeout(t, 200*time.Millisecond)
	e := newHibEnv(t)
	pane, sub := e.claudePane(t, CreatePaneOptions{})
	if err := e.mgr.HibernatePane(pane.ID); err != nil {
		t.Fatal(err)
	}
	// What chats.Send does for a sleeping chat: the text and its Enter are
	// queued behind the wake, then the turn is marked.
	if err := e.mgr.DeliverInput(pane, []byte(pasteOpen2("do it"))); err != nil {
		t.Fatal(err)
	}
	if err := e.mgr.DeliverInput(pane, []byte("\r")); err != nil {
		t.Fatal(err)
	}
	pane.MarkOrchestratorTurn(time.Now())
	sub.waitOutput(t, "do it", 5*time.Second)
	time.Sleep(100 * time.Millisecond)
	if o, _ := pane.TurnOrigin(); o != OriginOrchestrator {
		t.Fatalf("origin = %v, want OriginOrchestrator once the queued prompt is delivered", o)
	}
	if err := pane.Write([]byte("mine\r")); err != nil {
		t.Fatal(err)
	}
	if o, _ := pane.TurnOrigin(); o != OriginUser {
		t.Fatalf("origin = %v, want OriginUser for the next prompt", o)
	}
}

func pasteOpen2(s string) string { return string(pasteOpen) + s + string(pasteClose) }
