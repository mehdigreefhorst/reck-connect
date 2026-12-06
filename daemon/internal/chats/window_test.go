package chats

import (
	"path/filepath"
	"testing"
	"time"
)

func at(s string) time.Time {
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		panic(err)
	}
	return t
}

// A window of a transcript: its text messages and the send_message calls
// made in it, by time (issue #281: a report shows its turn).
func TestReadWindow_MessagesAndSendsInTheWindow(t *testing.T) {
	w, err := ReadWindow(filepath.Join("testdata", "turn.jsonl"), at("2026-12-06T10:00:00Z"), at("2026-12-06T10:05:00Z"), 100)
	if err != nil {
		t.Fatal(err)
	}
	var texts []string
	for _, m := range w.Messages {
		texts = append(texts, m.Role+": "+m.Text)
	}
	want := []string{
		"user: Fix the login timeout",
		"assistant: Looking at the session code.",
		"assistant: Fixed: the timeout is now 30 minutes.",
	}
	if len(texts) != len(want) {
		t.Fatalf("messages = %q", texts)
	}
	for i := range want {
		if texts[i] != want[i] {
			t.Errorf("message %d = %q, want %q", i, texts[i], want[i])
		}
	}
	if w.Messages[0].At != "2026-12-06T10:00:01Z" {
		t.Errorf("at = %q", w.Messages[0].At)
	}
	if len(w.Sends) != 1 || w.Sends[0].Chat != "station|web|s:x" || w.Sends[0].Text != "Please also add a test" || w.Sends[0].At != "2026-12-06T10:02:00Z" {
		t.Errorf("sends = %+v", w.Sends)
	}
	if w.Truncated {
		t.Error("not truncated")
	}
}

func TestReadWindow_OpenEndsAndCapKeepsTheLatest(t *testing.T) {
	w, err := ReadWindow(filepath.Join("testdata", "turn.jsonl"), time.Time{}, at("2026-12-06T10:05:00Z"), 2)
	if err != nil {
		t.Fatal(err)
	}
	if len(w.Messages) != 2 || w.Messages[0].Text != "Looking at the session code." || !w.Truncated {
		t.Errorf("window = %+v", w)
	}
	all, err := ReadWindow(filepath.Join("testdata", "turn.jsonl"), time.Time{}, time.Time{}, 100)
	if err != nil {
		t.Fatal(err)
	}
	if len(all.Messages) != 7 {
		t.Errorf("all = %d messages", len(all.Messages))
	}
}

func TestReadWindow_MissingFile(t *testing.T) {
	if _, err := ReadWindow(filepath.Join(t.TempDir(), "nope.jsonl"), time.Time{}, time.Time{}, 10); err == nil {
		t.Error("want an error")
	}
}
