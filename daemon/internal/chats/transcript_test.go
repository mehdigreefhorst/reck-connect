package chats

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/rudie-verweij/reck-connect/daemon/internal/sessions"
	"github.com/rudie-verweij/reck-connect/proto"
)

const fixture = "testdata/session.jsonl"

func texts(ms []proto.ChatMessage) []string {
	out := make([]string, len(ms))
	for i, m := range ms {
		out[i] = m.Role + ": " + m.Text
	}
	return out
}

func TestReadMessages_LastN(t *testing.T) {
	ms, err := ReadMessages(fixture, 3)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		"assistant: I found the bug in the Dialog component.",
		"user: great, also add a test",
		"assistant: The Escape fix is merged and live.\nAll 795 tests pass.",
	}
	got := texts(ms)
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("last 3 text messages:\n got %q\nwant %q", got, want)
	}
	if ms[2].At != "2026-12-01T10:09:00Z" {
		t.Errorf("timestamp not carried: %q", ms[2].At)
	}
	all, _ := ReadMessages(fixture, 100)
	if len(all) != 4 {
		t.Errorf("want 4 real messages (thinking, tool_use-only, tool_result, meta, sidechain, blob, summary skipped), got %d: %q", len(all), texts(all))
	}
}

func TestReadMessages_TruncatedLastLine(t *testing.T) {
	raw, _ := os.ReadFile(fixture)
	p := filepath.Join(t.TempDir(), "s.jsonl")
	// Claude is mid-append: the final line is cut off.
	if err := os.WriteFile(p, append(raw, []byte(`{"type":"assistant","message":{"role":"assistant","content":[{"type":"text","text":"half`)...), 0o600); err != nil {
		t.Fatal(err)
	}
	ms, err := ReadMessages(p, 100)
	if err != nil {
		t.Fatalf("a partial last line must not be an error: %v", err)
	}
	if len(ms) != 4 {
		t.Errorf("partial line must be ignored, got %d messages", len(ms))
	}
}

func TestReadMessages_MissingFile(t *testing.T) {
	if _, err := ReadMessages(filepath.Join(t.TempDir(), "nope.jsonl"), 5); err == nil {
		t.Error("want an error for a missing transcript")
	}
}

func TestLastAssistantText(t *testing.T) {
	got, err := LastAssistantText(fixture)
	if err != nil || got != "The Escape fix is merged and live.\nAll 795 tests pass." {
		t.Fatalf("got %q, %v", got, err)
	}
}

// searchSource: project p1 with n closed Claude sessions; each transcript is
// the fixture unless overridden.
func searchSource(t *testing.T, names []string, bodies map[string]string) (*fakeSource, string) {
	t.Helper()
	dir := t.TempDir()
	src := &fakeSource{
		projects:    []proto.Project{{ID: "p1", Name: "P1"}},
		panes:       map[string][]PaneView{},
		sessions:    map[string][]sessions.Entry{},
		transcripts: map[string]string{},
	}
	for i, name := range names {
		sid := fmt.Sprintf("s-%02d", i)
		src.sessions["p1"] = append(src.sessions["p1"], sessions.Entry{
			SessionID: sid, Name: name, Kind: proto.PaneKindClaude, LastActiveAt: ago(time.Duration(i+1) * time.Hour),
		})
		path := filepath.Join(dir, sid+".jsonl")
		body, ok := bodies[name]
		if !ok {
			body = `{"type":"user","message":{"role":"user","content":"nothing relevant here"}}` + "\n"
		}
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		src.transcripts["p1/"+sid] = path
	}
	return src, dir
}

func TestSearch_NameAndContent(t *testing.T) {
	fx, _ := os.ReadFile(fixture)
	src, _ := searchSource(t, []string{"content chat", "the ESCAPE key chat", "unrelated"}, map[string]string{"content chat": string(fx)})
	hits, truncated, err := listerWith(src, true).Search(context.Background(), "escape", 0)
	if err != nil || truncated {
		t.Fatalf("err=%v truncated=%v", err, truncated)
	}
	if len(hits) != 2 {
		t.Fatalf("want 2 hits, got %+v", hits)
	}
	if hits[0].Chat.Name != "the ESCAPE key chat" || !hits[0].MatchedName {
		t.Errorf("name match must rank first: %+v", hits[0])
	}
	h := hits[1]
	if h.Chat.Name != "content chat" || h.MatchedName {
		t.Errorf("content hit: %+v", h)
	}
	if !strings.Contains(strings.ToLower(h.Snippet), "escape") || len([]rune(h.Snippet)) > 200 || strings.Contains(h.Snippet, "\n") {
		t.Errorf("snippet must contain the match, be <=200 runes and single-line: %q", h.Snippet)
	}
}

func TestSearch_OnlyRealMessageText(t *testing.T) {
	fx, _ := os.ReadFile(fixture)
	src, _ := searchSource(t, []string{"c"}, map[string]string{"c": string(fx)})
	l := listerWith(src, true)
	for _, q := range []string{"zebra-only-in-tool-output", "quokka-only-in-blob", "hidden reasoning", "sidechain subagent"} {
		if hits, _, _ := l.Search(context.Background(), q, 0); len(hits) != 0 {
			t.Errorf("%q lives outside user/assistant text and must not match: %+v", q, hits)
		}
	}
}

func TestSearch_LimitAndTruncation(t *testing.T) {
	names := make([]string, 60)
	for i := range names {
		names[i] = fmt.Sprintf("needle %02d", i)
	}
	src, _ := searchSource(t, names, nil)
	l := listerWith(src, true)
	hits, truncated, _ := l.Search(context.Background(), "NEEDLE", 0)
	if len(hits) != DefaultSearchLimit || !truncated {
		t.Errorf("default limit: got %d hits, truncated=%v", len(hits), truncated)
	}
	if hits[0].Chat.Name != "needle 00" {
		t.Errorf("most recent first, got %q", hits[0].Chat.Name)
	}
	hits, truncated, _ = l.Search(context.Background(), "needle", 500)
	if len(hits) != MaxSearchLimit || !truncated {
		t.Errorf("limit is capped at %d: got %d, truncated=%v", MaxSearchLimit, len(hits), truncated)
	}
	hits, truncated, _ = l.Search(context.Background(), "needle 07", 5)
	if len(hits) != 1 || truncated {
		t.Errorf("exact: got %d, truncated=%v", len(hits), truncated)
	}
}

func TestSearch_ArchivedHitsMarked(t *testing.T) {
	src, _ := searchSource(t, []string{"needle"}, nil)
	src.projects[0].Archived = true
	hits, _, _ := listerWith(src, true).Search(context.Background(), "needle", 0)
	if len(hits) != 1 || !hits[0].Chat.Archived {
		t.Fatalf("archived project chats are searched and marked: %+v", hits)
	}
}

func TestSearch_EmptyQueryRejected(t *testing.T) {
	src, _ := searchSource(t, []string{"a"}, nil)
	for _, q := range []string{"", "   "} {
		if _, _, err := listerWith(src, true).Search(context.Background(), q, 0); err == nil {
			t.Errorf("query %q must be rejected", q)
		}
	}
}

func TestSearch_MissingTranscriptSkipped(t *testing.T) {
	src, _ := searchSource(t, []string{"a", "needle in name"}, nil)
	delete(src.transcripts, "p1/s-00")
	hits, _, err := listerWith(src, true).Search(context.Background(), "needle", 0)
	if err != nil || len(hits) != 1 {
		t.Fatalf("a chat without a transcript is skipped, not an error: %v %+v", err, hits)
	}
}

func TestSearch_StopsWhenCancelledOrOverBudget(t *testing.T) {
	fx, _ := os.ReadFile(fixture)
	src, _ := searchSource(t, []string{"content chat", "the ESCAPE key chat"}, map[string]string{"content chat": string(fx)})
	l := listerWith(src, true)

	gone, cancel := context.WithCancel(context.Background())
	cancel()
	hits, truncated, err := l.Search(gone, "escape", 0)
	if err != nil {
		t.Fatal(err)
	}
	if !truncated || len(hits) != 1 || !hits[0].MatchedName {
		t.Fatalf("a cancelled search returns the name matches and says it is incomplete: truncated=%v hits=%+v", truncated, hits)
	}

	l.SearchBudget = time.Nanosecond
	hits, truncated, err = l.Search(context.Background(), "escape", 0)
	if err != nil || !truncated || len(hits) != 1 {
		t.Fatalf("over budget: err=%v truncated=%v hits=%+v", err, truncated, hits)
	}
}
