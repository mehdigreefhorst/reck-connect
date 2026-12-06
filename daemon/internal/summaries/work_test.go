package summaries

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func mustTime(t *testing.T, s string) time.Time {
	t.Helper()
	v, err := time.Parse(time.RFC3339, s)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func TestWorkSince_CountsOnlyAfterSince(t *testing.T) {
	w, err := WorkSince("testdata/work.jsonl", mustTime(t, "2026-12-03T09:30:00Z"))
	if err != nil {
		t.Fatal(err)
	}
	// Bash, Write, Read after since; the sidechain Edit and the old Edit do not count.
	if w.ToolCalls != 3 || w.FileEdits != 1 || w.ReplyChars != len("Done: 12345") {
		t.Fatalf("work = %+v", w)
	}
	if !w.Last.Equal(mustTime(t, "2026-12-03T10:00:05Z")) {
		t.Fatalf("last = %v", w.Last)
	}
	all, err := WorkSince("testdata/work.jsonl", time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	if all.ToolCalls != 4 || all.FileEdits != 2 {
		t.Fatalf("all work = %+v", all)
	}
	if _, err := WorkSince("testdata/missing.jsonl", time.Time{}); err == nil {
		t.Fatal("a missing transcript is an error")
	}
}

func TestWork_Real(t *testing.T) {
	cases := []struct {
		w    Work
		want bool
	}{
		{Work{ToolCalls: 4}, false},
		{Work{ToolCalls: 5}, true},
		{Work{FileEdits: 1}, true},
		{Work{ReplyChars: 1999}, false},
		{Work{ReplyChars: 2000}, true},
		{Work{}, false},
	}
	for _, c := range cases {
		if got := c.w.Real(); got != c.want {
			t.Errorf("%+v.Real() = %v, want %v", c.w, got, c.want)
		}
	}
}

func TestLastModel(t *testing.T) {
	if got := LastModel("testdata/work.jsonl"); got != "claude-sonnet-y" {
		t.Fatalf("LastModel = %q", got)
	}
	if got := LastModel("testdata/missing.jsonl"); got != "" {
		t.Fatalf("missing transcript: %q", got)
	}
}

func TestLastReplyExcerpt_KeepsStartAndEnd(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "t.jsonl")
	long := "START " + strings.Repeat("middle ", 500) + " THE END"
	line := `{"type":"assistant","timestamp":"2026-12-03T10:00:05Z","message":{"id":"m","role":"assistant","content":[{"type":"text","text":"` + long + `"}],"stop_reason":"end_turn"}}` + "\n"
	if err := os.WriteFile(path, []byte(line), 0o600); err != nil {
		t.Fatal(err)
	}
	got := LastReplyExcerpt(path, 100)
	if n := len([]rune(got)); n > 100 {
		t.Fatalf("excerpt has %d runes, want at most 100", n)
	}
	if !strings.HasPrefix(got, "START") || !strings.HasSuffix(got, "THE END") || !strings.Contains(got, " … ") {
		t.Fatalf("excerpt = %q", got)
	}
	if got := LastReplyExcerpt("testdata/work.jsonl", 100); got != "Done: 12345" {
		t.Fatalf("short reply kept whole: %q", got)
	}
}

// inb-173: the turn's last text reaches the file after the Stop is seen,
// so the reply is chosen by time, not by the file's length then.
func TestLastReplyExcerptAt_ByTime(t *testing.T) {
	path := filepath.Join(t.TempDir(), "t.jsonl")
	text := func(ts, s string) string {
		return `{"type":"assistant","timestamp":"` + ts + `","message":{"id":"` + ts + `","role":"assistant","content":[{"type":"text","text":"` + s + `"}]}}` + "\n"
	}
	user := func(ts, s string) string {
		return `{"type":"user","timestamp":"` + ts + `","message":{"role":"user","content":"` + s + `"}}` + "\n"
	}
	body := text("2026-12-06T10:49:47.000Z", "Building the second page now.") +
		text("2026-12-06T10:50:13.795Z", "Orchestrator, for each press: tell me.") +
		user("2026-12-06T10:51:15.945Z", "next prompt") +
		text("2026-12-06T10:51:19.290Z", "Checking reck-connect.")
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	ended := time.Date(2026, 12, 6, 10, 50, 13, 900_000_000, time.UTC)
	if got := LastReplyExcerptAt(path, ended, 1500); got != "Orchestrator, for each press: tell me." {
		t.Fatalf("reply of the turn that ended: %q", got)
	}
	if got := LastReplyExcerptAt(path, time.Time{}, 1500); got != "Checking reck-connect." {
		t.Fatalf("zero time means the last reply: %q", got)
	}
}
