package pty

import (
	"testing"
	"time"

	"github.com/rudie-verweij/reck-connect/daemon/internal/events"
	"github.com/rudie-verweij/reck-connect/proto"
)

func TestReadyForInput(t *testing.T) {
	e := newHibEnv(t)
	p, err := e.mgr.CreatePane("p1", proto.PaneKindClaude, 80, 24)
	if err != nil {
		t.Fatal(err)
	}
	if p.ReadyForInput() {
		t.Fatal("a pane whose agent has not reported session_start is not ready")
	}
	p.RecordEvent(events.Event{Kind: events.KindSessionStart, At: time.Now()})
	if !p.ReadyForInput() {
		t.Fatal("ready after session_start")
	}
	p.RecordEvent(events.Event{Kind: events.KindPermissionRequest, At: time.Now()})
	if p.ReadyForInput() {
		t.Fatal("a pane waiting on the user is not ready")
	}
	p.RecordEvent(events.Event{Kind: events.KindStop, At: time.Now()})
	if !p.ReadyForInput() {
		t.Fatal("ready again once the prompt is answered")
	}
	if err := e.mgr.HibernatePane(p.ID); err != nil {
		t.Fatal(err)
	}
	if !p.ReadyForInput() {
		t.Fatal("a sleeping pane is ready: input wakes it and is held until it is up")
	}
	if err := e.mgr.WakePane(p.ID); err != nil {
		t.Fatal(err)
	}
	if p.ReadyForInput() {
		t.Fatal("after a restart the new process must report session_start again")
	}
}
