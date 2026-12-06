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
		t.Fatalf("main back: %v came while it was hidden", ids(got))
	}
}

// PR #297 review: main (A) hidden, B the only visible orchestrator. The
// notice reaches B only, also when A is told about a report meanwhile or
// swept at a daemon start.
func TestStandIns_HiddenMainDoesNotSeeTheRedirectedNotice(t *testing.T) {
	s, key, _, _ := withIssues(t)
	if err := s.Subscribe("issues", chatA); err != nil {
		t.Fatal(err)
	}
	s.SetStandIns(func(chat string) []string {
		if chat == chatA {
			return []string{chatB}
		}
		return nil
	})
	if _, err := s.Post("issues", key, msg("Decision page done")); err != nil {
		t.Fatal(err)
	}
	report, err := s.PostInternal(Personal(chatA), Message{From: "web", Title: "report"})
	if err != nil {
		t.Fatal(err)
	}
	if got := ids(s.Pending(chatA)); !slices.Equal(got, []string{report}) {
		t.Fatalf("hidden main pending %v, want only its report %s", got, report)
	}
	if err := s.MarkRead(chatA, s.Pending(chatA)); err != nil {
		t.Fatal(err)
	}
	if swept := s.ChatsWithPending(); slices.Contains(swept, chatA) || !slices.Contains(swept, chatB) {
		t.Fatalf("swept %v: the session, not main", swept)
	}
}

// PR #297 review: main (A) visible with a visible session B; both get the
// notice, and B reading first does not take it from A.
func TestStandIns_VisibleMainKeepsANoticeASessionReadFirst(t *testing.T) {
	s, key, _, _ := withIssues(t)
	if err := s.Subscribe("issues", chatA); err != nil {
		t.Fatal(err)
	}
	s.SetStandIns(func(chat string) []string {
		if chat == chatA {
			return []string{chatA, chatB}
		}
		return nil
	})
	m, err := s.Post("issues", key, msg("Decision page done"))
	if err != nil {
		t.Fatal(err)
	}
	if err := s.MarkRead(chatB, s.Pending(chatB)); err != nil {
		t.Fatal(err)
	}
	if got := ids(s.Pending(chatA)); !slices.Equal(got, []string{m.ID}) {
		t.Fatalf("visible main pending %v, want %s", got, m.ID)
	}
}

// Un-hiding main (Mehdi: while hidden it "temporarily doesn't receive"
// them): it does not get what its stand-ins had while it was hidden, read
// by a session or not, which includes what it had left unread from before
// (the stand-ins start from its position, so a session saw that too). It
// gets all that comes after.
func TestStandIns_UnhiddenMainSkipsWhatCameWhileHidden(t *testing.T) {
	s, key, _, _ := withIssues(t)
	if err := s.Subscribe("issues", chatA); err != nil {
		t.Fatal(err)
	}
	before, _ := s.Post("issues", key, msg("before hiding, unread"))
	hidden := true
	s.SetStandIns(func(chat string) []string {
		if chat == chatA && hidden {
			return []string{chatB}
		}
		return nil
	})
	if _, err := s.Post("issues", key, msg("while hidden, unread by B")); err != nil {
		t.Fatal(err)
	}
	if got := ids(s.Pending(chatB)); !slices.Contains(got, before.ID) {
		t.Fatalf("while main is hidden its stand-in has %s too: %v", before.ID, got)
	}
	hidden = false
	after, _ := s.Post("issues", key, msg("after"))
	if got := ids(s.Pending(chatA)); !slices.Equal(got, []string{after.ID}) {
		t.Fatalf("main back: pending %v, want only %s (%s went to its stand-in)", got, after.ID, before.ID)
	}
}

// #298: main (A) hidden, its only stand-in B closes and A is shown again.
// What B had not read comes back to A; what B read stays skipped.
func TestUncover_TheLastStandInsUnreadComeBack(t *testing.T) {
	s, key, _, _ := withIssues(t)
	if err := s.Subscribe("issues", chatA); err != nil {
		t.Fatal(err)
	}
	hidden := true
	s.SetStandIns(func(chat string) []string {
		if chat == chatA && hidden {
			return []string{chatB}
		}
		return nil
	})
	read, _ := s.Post("issues", key, msg("read by B"))
	if err := s.MarkRead(chatB, s.Pending(chatB)); err != nil {
		t.Fatal(err)
	}
	unread, _ := s.Post("issues", key, msg("Decision page done, unread by B"))
	hidden = false
	var told [][]string
	s.OnPosted(func(c []string) { told = append(told, c) })
	if err := s.Uncover(chatA, chatB, false); err != nil {
		t.Fatal(err)
	}
	if len(told) != 1 || !slices.Equal(told[0], []string{chatA}) {
		t.Fatalf("main must be told at once, told %v", told)
	}
	if got := ids(s.Pending(chatA)); !slices.Equal(got, []string{unread.ID}) {
		t.Fatalf("main back: pending %v, want %s (not %s, B read it)", got, unread.ID, read.ID)
	}
}

// #298: the stand-in was mid-turn when it closed, so what it read may not
// have been acted on: everything from main's hidden time comes back.
func TestUncover_MidTurnGivesBackAll(t *testing.T) {
	s, key, _, _ := withIssues(t)
	if err := s.Subscribe("issues", chatA); err != nil {
		t.Fatal(err)
	}
	hidden := true
	s.SetStandIns(func(chat string) []string {
		if chat == chatA && hidden {
			return []string{chatB}
		}
		return nil
	})
	first, _ := s.Post("issues", key, msg("read by B, turn cut off"))
	if err := s.MarkRead(chatB, s.Pending(chatB)); err != nil {
		t.Fatal(err)
	}
	second, _ := s.Post("issues", key, msg("unread"))
	hidden = false
	if err := s.Uncover(chatA, chatB, true); err != nil {
		t.Fatal(err)
	}
	if got := ids(s.Pending(chatA)); !slices.Equal(got, []string{first.ID, second.ID}) {
		t.Fatalf("main back: pending %v, want both", got)
	}
}
