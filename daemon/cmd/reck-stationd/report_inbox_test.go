package main

import (
	"testing"
	"time"

	"github.com/rudie-verweij/reck-connect/daemon/internal/inbox"
	"github.com/rudie-verweij/reck-connect/proto"
)

// A report posted to its orchestrator's inbox keeps when its turn started
// (issue #281); the rest of the message is as before.
func TestReportInbox_CarriesTurnAt(t *testing.T) {
	store, err := inbox.Open(t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	post := reportInbox(store)
	orch := "station|__reck_orchestrator__|s:o1"
	rep := proto.ChatReport{ChatID: "station|web|s:x", Project: "web", ChatName: "fix-login",
		Outcome: "finished", Summary: "tests pass", TurnAt: "2026-12-06T10:00:00Z"}
	if err := post(orch, rep); err != nil {
		t.Fatal(err)
	}
	ms := store.Messages(inbox.Personal(orch), 10)
	if len(ms) != 1 {
		t.Fatalf("messages = %+v", ms)
	}
	m := ms[0]
	want := time.Date(2026, 12, 6, 10, 0, 0, 0, time.UTC)
	if !m.TurnAt.Equal(want) {
		t.Errorf("turn_at = %v, want %v", m.TurnAt, want)
	}
	if m.From != "web / fix-login" || m.Title != "finished: tests pass" || m.SenderChat != rep.ChatID || m.Status != "finished" {
		t.Errorf("message = %+v", m)
	}
}

func TestReportInbox_NoTurnAtStaysEmpty(t *testing.T) {
	store, err := inbox.Open(t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	orch := "station|__reck_orchestrator__|s:o1"
	if err := reportInbox(store)(orch, proto.ChatReport{ChatID: "station|web|s:x", Outcome: "failed", TurnAt: "garbage"}); err != nil {
		t.Fatal(err)
	}
	if m := store.Messages(inbox.Personal(orch), 1)[0]; !m.TurnAt.IsZero() {
		t.Errorf("turn_at = %v, want zero", m.TurnAt)
	}
}
