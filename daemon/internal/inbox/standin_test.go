package inbox

import (
	"slices"
	"testing"
)

const chatC = "station|web|s:cccccccc-cccc-4ccc-8ccc-cccccccccccc"

// #283 round 2: while chat A (the main orchestrator) has stand-ins, a notice
// in a named inbox A subscribes to goes to them; A's personal inbox does not.
func TestStandIns_NamedInboxNoticesGoToTheStandIns(t *testing.T) {
	s, key, _, _ := withIssues(t)
	if err := s.Subscribe("issues", chatA); err != nil {
		t.Fatal(err)
	}
	var told [][]string
	s.OnPosted(func(c []string) { told = append(told, c) })
	s.SetStandIns(func(chat string) []string {
		if chat == chatA {
			return []string{chatB, chatC}
		}
		return nil
	})
	m, err := s.Post("issues", key, msg("pr merged"))
	if err != nil {
		t.Fatal(err)
	}
	if len(told) != 1 || !slices.Equal(told[0], []string{chatB, chatC}) {
		t.Fatalf("told %v, want the stand-ins", told)
	}
	for _, c := range []string{chatB, chatC} {
		if got := ids(s.Pending(c)); !slices.Equal(got, []string{m.ID}) {
			t.Fatalf("%s pending %v", c, got)
		}
	}
	if err := s.MarkRead(chatB, s.Pending(chatB)); err != nil {
		t.Fatal(err)
	}
	if len(s.Pending(chatB)) != 0 || len(s.Pending(chatC)) != 1 {
		t.Fatal("each stand-in reads for itself")
	}
	if _, err := s.PostInternal(Personal(chatA), Message{From: "web", Title: "report"}); err != nil {
		t.Fatal(err)
	}
	if got := told[len(told)-1]; !slices.Equal(got, []string{chatA}) {
		t.Fatalf("a personal inbox is never redirected, told %v", got)
	}
}

// A stand-in starts where the chat it stands in for has read, not at the
// start of the inbox's history.
func TestStandIns_StartWhereTheOriginalHasRead(t *testing.T) {
	s, key, _, _ := withIssues(t)
	if err := s.Subscribe("issues", chatA); err != nil {
		t.Fatal(err)
	}
	old, _ := s.Post("issues", key, msg("old"))
	if err := s.MarkRead(chatA, s.Pending(chatA)); err != nil {
		t.Fatal(err)
	}
	unread, _ := s.Post("issues", key, msg("unread"))
	s.SetStandIns(func(chat string) []string {
		if chat == chatA {
			return []string{chatA, chatB}
		}
		return nil
	})
	if got := ids(s.Pending(chatB)); !slices.Equal(got, []string{unread.ID}) {
		t.Fatalf("pending %v, want only %s (not %s)", got, unread.ID, old.ID)
	}
	if !slices.Contains(s.ChatsWithPending(), chatB) {
		t.Fatal("a stand-in with unread notices is told after a restart")
	}
}

func TestStandIns_NilKeepsTheSubscriber(t *testing.T) {
	s, key, _, _ := withIssues(t)
	if err := s.Subscribe("issues", chatA); err != nil {
		t.Fatal(err)
	}
	var told []string
	s.OnPosted(func(c []string) { told = c })
	s.SetStandIns(func(string) []string { return nil })
	if _, err := s.Post("issues", key, msg("x")); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(told, []string{chatA}) {
		t.Fatalf("told %v", told)
	}
}

// Review: an old position from an earlier subscription does not hand a
// stand-in what the original has already read; and what a stand-in reads
// is read for the original too, so main is not told it again on return.
func TestStandIns_ReadPositionsAreShared(t *testing.T) {
	s, key, _, _ := withIssues(t)
	if err := s.Subscribe("issues", chatB); err != nil {
		t.Fatal(err)
	}
	if err := s.Unsubscribe("issues", chatB); err != nil {
		t.Fatal(err)
	}
	if err := s.Subscribe("issues", chatA); err != nil {
		t.Fatal(err)
	}
	old, _ := s.Post("issues", key, msg("old"))
	if err := s.MarkRead(chatA, s.Pending(chatA)); err != nil {
		t.Fatal(err)
	}
	s.SetStandIns(func(chat string) []string {
		if chat == chatA {
			return []string{chatB}
		}
		return nil
	})
	fresh, _ := s.Post("issues", key, msg("fresh"))
	if got := ids(s.Pending(chatB)); !slices.Equal(got, []string{fresh.ID}) {
		t.Fatalf("pending %v, want only %s (%s was read by main)", got, fresh.ID, old.ID)
	}
	if err := s.MarkRead(chatB, s.Pending(chatB)); err != nil {
		t.Fatal(err)
	}
	s.SetStandIns(nil)
	if got := s.Pending(chatA); len(got) != 0 {
		t.Fatalf("main back: %v was read by its stand-in", ids(got))
	}
}
