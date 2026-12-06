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

// msgLine is one transcript line written at `at`.
func msgLine(id, role, text string, at time.Time) string {
	return fmt.Sprintf(`{"type":%q,"uuid":%q,"timestamp":%q,"message":{"role":%q,"content":%q}}`+"\n",
		role, id, at.Format("2006-01-02T15:04:05.000Z07:00"), role, text)
}

// messagesSource has chats a and b in p1, c in p2 and the orchestrator's
// chat in a hidden project; each transcript's mtime is its last line.
func messagesSource(t *testing.T) *fakeSource {
	t.Helper()
	dir := t.TempDir()
	src := &fakeSource{
		projects:    []proto.Project{{ID: "p1", Name: "P1"}, {ID: "p2", Name: "P2"}, {ID: "__reck_orchestrator__", Name: "Orchestrator"}},
		panes:       map[string][]PaneView{},
		sessions:    map[string][]sessions.Entry{},
		transcripts: map[string]string{},
	}
	add := func(project, sid string, lines ...string) {
		src.sessions[project] = append(src.sessions[project], sessions.Entry{SessionID: sid, Name: "chat " + sid, Kind: proto.PaneKindClaude, LastActiveAt: t0})
		path := filepath.Join(dir, sid+".jsonl")
		if err := os.WriteFile(path, []byte(strings.Join(lines, "")), 0o600); err != nil {
			t.Fatal(err)
		}
		_ = os.Chtimes(path, t0, t0)
		src.transcripts[project+"/"+sid] = path
	}
	at := func(m int) time.Time { return t0.Add(time.Duration(m-60) * time.Minute) } // minute m of the hour before t0
	add("p1", "a",
		msgLine("a1", "user", "a early", at(1)),
		msgLine("a2", "assistant", "a reply", at(10)),
		`{"type":"user","uuid":"a-bad","timestamp":"not a time","message":{"role":"user","content":"bad time"}}`+"\n",
		msgLine("a3", "user", "a late", at(30)))
	add("p1", "b",
		msgLine("b1", "user", "b first", at(5)),
		msgLine("b2", "assistant", "b second", at(20)))
	add("p2", "c", msgLine("c1", "user", "c only", at(15)))
	add("__reck_orchestrator__", "o", msgLine("o1", "user", "orchestrator secret", at(12)))
	return src
}

func entryTexts(ms []proto.ChatMessageEntry) string {
	out := make([]string, len(ms))
	for i, m := range ms {
		out[i] = m.Text
	}
	return strings.Join(out, ", ")
}

func TestMessagesBetween_MergedInTimeOrderWithoutHiddenChats(t *testing.T) {
	l := listerWith(messagesSource(t), true)
	got, truncated, err := l.MessagesBetween(context.Background(), MessagesQuery{From: t0.Add(-time.Hour), To: t0})
	if err != nil || truncated {
		t.Fatalf("err=%v truncated=%v", err, truncated)
	}
	if want := "a early, b first, a reply, c only, b second, a late"; entryTexts(got) != want {
		t.Fatalf("got %q, want %q", entryTexts(got), want)
	}
	m := got[0]
	if m.ID != "a1" || m.ChatID != MakeID("station", "p1", "", "a") || m.ProjectID != "p1" || m.ProjectName != "P1" ||
		m.ChatName != "chat a" || m.Role != "user" || m.At != t0.Add(-59*time.Minute).Format(time.RFC3339Nano) {
		t.Fatalf("fields: %+v", m)
	}
}

func TestMessagesBetween_FromInclusiveToExclusive(t *testing.T) {
	l := listerWith(messagesSource(t), true)
	from, to := t0.Add(-50*time.Minute), t0.Add(-40*time.Minute) // minute 10 to minute 20
	got, _, _ := l.MessagesBetween(context.Background(), MessagesQuery{From: from, To: to})
	if want := "a reply, c only"; entryTexts(got) != want {
		t.Fatalf("got %q, want %q", entryTexts(got), want)
	}
}

func TestMessagesBetween_Filters(t *testing.T) {
	l := listerWith(messagesSource(t), true)
	q := MessagesQuery{From: t0.Add(-time.Hour), To: t0}
	for name, tc := range map[string]struct {
		q    func(MessagesQuery) MessagesQuery
		want string
	}{
		"project":   {func(q MessagesQuery) MessagesQuery { q.ProjectID = "p2"; return q }, "c only"},
		"chat":      {func(q MessagesQuery) MessagesQuery { q.ChatID = MakeID("station", "p1", "", "b"); return q }, "b first, b second"},
		"assistant": {func(q MessagesQuery) MessagesQuery { q.Role = "assistant"; return q }, "a reply, b second"},
		"hidden":    {func(q MessagesQuery) MessagesQuery { q.ProjectID = "__reck_orchestrator__"; return q }, ""},
	} {
		got, _, err := l.MessagesBetween(context.Background(), tc.q(q))
		if err != nil || entryTexts(got) != tc.want {
			t.Errorf("%s: got %q err=%v, want %q", name, entryTexts(got), err, tc.want)
		}
	}
}

func TestMessagesBetween_LimitTruncatesTheEarliest(t *testing.T) {
	l := listerWith(messagesSource(t), true)
	got, truncated, _ := l.MessagesBetween(context.Background(), MessagesQuery{From: t0.Add(-time.Hour), To: t0, Limit: 3})
	if !truncated || entryTexts(got) != "a early, b first, a reply" {
		t.Fatalf("got %q truncated=%v", entryTexts(got), truncated)
	}
	// Paging from the last at, dropping ids already seen, misses nothing.
	from, _ := time.Parse(time.RFC3339Nano, got[2].At)
	next, _, _ := l.MessagesBetween(context.Background(), MessagesQuery{From: from, To: t0, Limit: 3})
	if entryTexts(next) != "a reply, c only, b second" {
		t.Fatalf("next page: %q", entryTexts(next))
	}
}

func TestMessagesBetween_SkipsTranscriptsWrittenBeforeFrom(t *testing.T) {
	src := messagesSource(t)
	// b's file was last written long ago: whatever it says, it is not read.
	_ = os.Chtimes(src.transcripts["p1/b"], t0.Add(-48*time.Hour), t0.Add(-48*time.Hour))
	got, _, _ := listerWith(src, true).MessagesBetween(context.Background(), MessagesQuery{From: t0.Add(-time.Hour), To: t0})
	if strings.Contains(entryTexts(got), "b first") {
		t.Fatalf("an old transcript was read: %q", entryTexts(got))
	}
}

func TestMessagesBetween_CancelledIsAnError(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, _, err := listerWith(messagesSource(t), true).MessagesBetween(ctx, MessagesQuery{From: t0.Add(-time.Hour), To: t0}); err == nil {
		t.Fatal("a read cut short must not look complete")
	}
}

func TestMessagesBetween_LongTextIsCut(t *testing.T) {
	src := messagesSource(t)
	long := strings.Repeat("x", maxMessageRunes+10)
	if err := os.WriteFile(src.transcripts["p2/c"], []byte(msgLine("c1", "user", long, t0.Add(-time.Minute))), 0o600); err != nil {
		t.Fatal(err)
	}
	_ = os.Chtimes(src.transcripts["p2/c"], t0, t0)
	got, _, _ := listerWith(src, true).MessagesBetween(context.Background(), MessagesQuery{From: t0.Add(-time.Hour), To: t0, ProjectID: "p2"})
	if len(got) != 1 || len([]rune(got[0].Text)) != maxMessageRunes+1 || !strings.HasSuffix(got[0].Text, "…") {
		t.Fatalf("cut to %d runes and marked: %d", maxMessageRunes, len([]rune(got[0].Text)))
	}
}
