package pty

import (
	"errors"
	"testing"
	"time"

	"github.com/rudie-verweij/reck-connect/daemon/internal/events"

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
	p.MarkOrchestratorTurn(t0, Sender{})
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
	p.MarkOrchestratorTurn(time.Now(), Sender{})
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
	pane.MarkOrchestratorTurn(time.Now(), Sender{})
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

// Text the user types while the orchestrator's turn runs is queued by
// Claude Code and starts a turn of its own after it: the first Stop ends
// the orchestrator's turn, the next one the user's.
func TestEndTurn_QueuedUserTextDoesNotStealTheStop(t *testing.T) {
	p := originPane(t)
	if err := p.Write([]byte("orchestrator prompt\r")); err != nil {
		t.Fatal(err)
	}
	t0 := time.Now()
	p.MarkOrchestratorTurn(t0, Sender{})
	p.RecordEvent(events.Event{Kind: events.KindUserPrompt}) // the turn runs
	if err := p.Write([]byte("my own follow-up\r")); err != nil {
		t.Fatal(err)
	}
	if o, _ := p.TurnOrigin(); o != OriginUser {
		t.Fatalf("latest submit = %v, want OriginUser", o)
	}
	o, at, next := p.EndTurn()
	if o != OriginOrchestrator || !at.Equal(t0) || !next {
		t.Fatalf("first Stop ended (%v, %v, next=%v), want the orchestrator's turn with the user's queued", o, at, next)
	}
	o, _, next = p.EndTurn()
	if o != OriginUser || next {
		t.Fatalf("second Stop ended (%v, next=%v), want the user's turn", o, next)
	}
}

// A prompt submitted while nothing runs starts afresh: a turn that ended
// without a Stop (an interrupt) does not shift later Stops.
func TestEndTurn_SubmitWhileIdleDropsStaleTurns(t *testing.T) {
	p := originPane(t)
	if err := p.Write([]byte("first\r")); err != nil {
		t.Fatal(err)
	}
	p.RecordEvent(events.Event{Kind: events.KindUserPrompt})
	p.RecordEvent(events.Event{Kind: events.KindUserInterrupt}) // no Stop
	if err := p.Write([]byte("second\r")); err != nil {
		t.Fatal(err)
	}
	t1 := time.Now()
	p.MarkOrchestratorTurn(t1, Sender{})
	if o, at, next := p.EndTurn(); o != OriginOrchestrator || !at.Equal(t1) || next {
		t.Fatalf("Stop ended (%v, %v, next=%v), want the orchestrator's turn alone", o, at, next)
	}
}

// A wake that fails drops the queued input, so the orchestrator's submit
// never happens: the user's next Enter is the user's.
func TestTurnOrigin_FailedWakeClearsQueuedSubmit(t *testing.T) {
	p := originPane(t)
	p.mu.Lock()
	p.beginWakeLocked(nil)
	p.wake.queue = append(p.wake.queue, []byte("queued\r")...)
	p.mu.Unlock()
	p.MarkOrchestratorTurn(time.Now(), Sender{})
	p.wakeRestartDone(errors.New("resume failed"))
	p.mu.Lock()
	p.state = proto.PaneStateRunning
	p.mu.Unlock()
	if err := p.Write([]byte("mine\r")); err != nil {
		t.Fatal(err)
	}
	if o, _ := p.TurnOrigin(); o != OriginUser {
		t.Fatalf("origin = %v after a failed wake, want OriginUser", o)
	}
}

func TestRunningTurn_IsTheOldestOpenTurn(t *testing.T) {
	p := originPane(t)
	if err := p.Write([]byte("go\r")); err != nil {
		t.Fatal(err)
	}
	t0 := time.Now()
	p.MarkOrchestratorTurn(t0, Sender{})
	p.RecordEvent(events.Event{Kind: events.KindUserPrompt})
	if err := p.Write([]byte("mine\r")); err != nil {
		t.Fatal(err)
	}
	if o, at := p.RunningTurn(); o != OriginOrchestrator || !at.Equal(t0) {
		t.Fatalf("running turn = %v %v, want the orchestrator's", o, at)
	}
}
