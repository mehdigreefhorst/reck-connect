package inbox

import (
	"slices"
	"testing"
)

// #363: an orchestrator's note waits in the chat's own inbox until the
// chat reads it. It tells nobody and wakes nothing.
func TestNote_WaitsWithoutTellingTheChat(t *testing.T) {
	s, _, _, _ := withIssues(t)
	told := 0
	s.OnPosted(func([]string) { told++ })
	id, err := s.PostNote(chatA, "Orchestrator", "the API moved to v2")
	if err != nil {
		t.Fatal(err)
	}
	if told != 0 {
		t.Fatalf("a note tells nobody, onPosted ran %d times", told)
	}
	got := s.Pending(chatA)
	if !slices.Equal(ids(got), []string{id}) || !IsNote(got[0]) || got[0].From != "Orchestrator" || got[0].Body != "the API moved to v2" {
		t.Fatalf("the note is pending, as a note: %+v", got)
	}
	if _, ok := s.GatherDeadline(chatA, 0); ok {
		t.Fatal("a note sets no deadline to tell the chat")
	}
	if c := s.ChatsWithPending(); slices.Contains(c, chatA) {
		t.Fatalf("a chat with only a note is not told after a restart: %v", c)
	}
}

// A real message still is told, and the note comes along with it.
func TestNote_ComesAlongWithTheNextMessage(t *testing.T) {
	s, _, _, _ := withIssues(t)
	if _, err := s.PostNote(chatA, "Orchestrator", "fyi"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.PostInternal(Personal(chatA), Message{From: "x", Title: "finished", Status: "finished"}); err != nil {
		t.Fatal(err)
	}
	if _, ok := s.GatherDeadline(chatA, 0); !ok {
		t.Fatal("the real message sets a deadline")
	}
	if n := len(s.Pending(chatA)); n != 2 {
		t.Fatalf("both are pending: %d", n)
	}
	if !slices.Contains(s.ChatsWithPending(), chatA) {
		t.Fatal("the chat is told after a restart")
	}
}
