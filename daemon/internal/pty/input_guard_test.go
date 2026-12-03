package pty

import (
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/rudie-verweij/reck-connect/proto"

	"github.com/rudie-verweij/reck-connect/daemon/internal/events"
)

func TestMarkUnsubmitted(t *testing.T) {
	p := &Pane{}
	if _, typed := p.UnsubmittedInputAt(); typed {
		t.Fatal("a new pane has no unsubmitted text")
	}
	at := time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC)
	p.MarkUnsubmitted(at)
	got, typed := p.UnsubmittedInputAt()
	if !typed || !got.Equal(at) {
		t.Fatalf("got %v %v, want %v true", got, typed, at)
	}
	// The pane's own Enter clears it again, as for typed text.
	p.mu.Lock()
	p.noteInputLocked([]byte("\r"), at.Add(time.Second))
	p.mu.Unlock()
	if _, typed := p.UnsubmittedInputAt(); typed {
		t.Fatal("Enter must clear the mark")
	}
}

func TestWaking(t *testing.T) {
	p := &Pane{}
	if p.Waking() {
		t.Fatal("an ordinary pane is not waking")
	}
	p.hibernating = true
	if !p.Waking() {
		t.Fatal("a pane going to sleep counts as waking")
	}
	p.hibernating = false
	p.wake.inFlight = true
	if !p.Waking() {
		t.Fatal("a pane being woken counts as waking")
	}
}

func TestEventsSeen(t *testing.T) {
	if (&Pane{}).EventsSeen() != 0 {
		t.Fatal("a pane without a log has seen nothing")
	}
	p := &Pane{eventLog: events.NewLog(1)}
	p.eventLog.Append(events.Event{Kind: events.KindStop})
	p.eventLog.Append(events.Event{Kind: events.KindStop})
	if p.EventsSeen() != 2 {
		t.Fatalf("EventsSeen = %d, want 2", p.EventsSeen())
	}
}

// A pane is not put to sleep while a message is being typed into it.
func TestHibernateRefusedWhileTyping(t *testing.T) {
	p := &Pane{}
	p.state = proto.PaneStateRunning
	p.Cmd = &exec.Cmd{}
	p.InputLock().Lock()
	defer p.InputLock().Unlock()
	err := p.HibernateIfIdle(time.Second)
	if err == nil || !strings.Contains(err.Error(), "being typed") {
		t.Fatalf("err = %v, want a refusal while typing", err)
	}
}
