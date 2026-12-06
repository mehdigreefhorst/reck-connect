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
	got, next, err := l.MessagesBetween(context.Background(), MessagesQuery{From: t0.Add(-time.Hour), To: t0})
	if err != nil || !next.IsZero() {
		t.Fatalf("err=%v next=%v", err, next)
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

func TestMessagesBetween_LimitPagesWithoutGapsOrOverlap(t *testing.T) {
	l := listerWith(messagesSource(t), true)
	q := MessagesQuery{From: t0.Add(-time.Hour), To: t0, Limit: 3}
	got, next, _ := l.MessagesBetween(context.Background(), q)
	if entryTexts(got) != "a early, b first, a reply" || !next.Equal(t0.Add(-45*time.Minute)) {
		t.Fatalf("page 1: %q next=%v", entryTexts(got), next)
	}
	q.From = next
	got, next, _ = l.MessagesBetween(context.Background(), q)
	if entryTexts(got) != "c only, b second, a late" || !next.IsZero() {
		t.Fatalf("page 2 starts at next, with nothing repeated: %q next=%v", entryTexts(got), next)
	}
}

// Messages that share the page's last instant all go to the next page,
// so a caller paging from next never loops and never needs to dedupe.
func TestMessagesBetween_TiesAtTheLimitMoveToTheNextPage(t *testing.T) {
	src := messagesSource(t)
	tie := t0.Add(-50 * time.Minute) // a reply is at minute 10 too
	if err := os.WriteFile(src.transcripts["p2/c"], []byte(msgLine("c1", "user", "c tie", tie)), 0o600); err != nil {
		t.Fatal(err)
	}
	_ = os.Chtimes(src.transcripts["p2/c"], t0, t0)
	l := listerWith(src, true)
	got, next, _ := l.MessagesBetween(context.Background(), MessagesQuery{From: t0.Add(-time.Hour), To: t0, Limit: 3})
	if entryTexts(got) != "a early, b first" || !next.Equal(tie) {
		t.Fatalf("the tied pair waits for page 2: %q next=%v", entryTexts(got), next)
	}
	got, _, _ = l.MessagesBetween(context.Background(), MessagesQuery{From: next, To: t0, Limit: 3})
	if !strings.HasPrefix(entryTexts(got), "a reply, c tie") && !strings.HasPrefix(entryTexts(got), "c tie, a reply") {
		t.Fatalf("page 2: %q", entryTexts(got))
	}
}

func TestMessagesBetween_AHiddenChatIdFindsNothing(t *testing.T) {
	l := listerWith(messagesSource(t), true)
	got, _, err := l.MessagesBetween(context.Background(), MessagesQuery{From: t0.Add(-time.Hour), To: t0,
		ChatID: MakeID("station", "__reck_orchestrator__", "", "o")})
	if err != nil || len(got) != 0 {
		t.Fatalf("the orchestrator's chat: %q %v", entryTexts(got), err)
	}
}

// A transcript is nearly, not strictly, in time order (a prompt queued
// mid-turn): a line just before to that follows one past it still counts.
func TestMessagesBetween_ToleratesSlightlyOutOfOrderLines(t *testing.T) {
	src := messagesSource(t)
	to := t0.Add(-10 * time.Minute)
	body := msgLine("c1", "user", "past to", to.Add(time.Second)) + msgLine("c2", "user", "just before to", to.Add(-time.Second))
	if err := os.WriteFile(src.transcripts["p2/c"], []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	_ = os.Chtimes(src.transcripts["p2/c"], t0, t0)
	got, _, _ := listerWith(src, true).MessagesBetween(context.Background(), MessagesQuery{From: t0.Add(-time.Hour), To: to, ProjectID: "p2"})
	if entryTexts(got) != "just before to" {
		t.Fatalf("got %q", entryTexts(got))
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

// #308: each message carries the branch its transcript line was written on.
func TestMessagesBetween_GivesEachMessagesBranch(t *testing.T) {
	src := messagesSource(t)
	body := `{"type":"user","uuid":"c1","timestamp":"` + t0.Add(-2*time.Minute).Format(time.RFC3339) + `","gitBranch":"feat/login-308","message":{"role":"user","content":"on a branch"}}` + "\n" +
		`{"type":"assistant","uuid":"c3","timestamp":"` + t0.Add(-90*time.Second).Format(time.RFC3339) + `","gitBranch":"main","message":{"role":"assistant","content":[{"type":"text","text":"a reply in blocks"}]}}` + "\n" +
		msgLine("c2", "assistant", "no branch recorded", t0.Add(-time.Minute))
	if err := os.WriteFile(src.transcripts["p2/c"], []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	_ = os.Chtimes(src.transcripts["p2/c"], t0, t0)
	got, _, err := listerWith(src, true).MessagesBetween(context.Background(), MessagesQuery{From: t0.Add(-time.Hour), To: t0, ProjectID: "p2"})
	if err != nil || len(got) != 3 {
		t.Fatalf("got %q err=%v", entryTexts(got), err)
	}
	if got[0].Branch != "feat/login-308" || got[1].Branch != "main" || got[2].Branch != "" {
		t.Fatalf("branches: %q, %q, %q", got[0].Branch, got[1].Branch, got[2].Branch)
	}
}
