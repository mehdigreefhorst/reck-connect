package chats

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/rudie-verweij/reck-connect/daemon/internal/events"
	"github.com/rudie-verweij/reck-connect/daemon/internal/pty"
)

func TestJournalEvent_SenderFromTheTurnThatSubmitted(t *testing.T) {
	at := time.Date(2026, 12, 7, 9, 0, 0, 0, time.UTC)
	e := events.Event{Kind: events.KindUserPrompt, At: at, Data: []byte(`{"prompt":"go on"}`)}
	orch := pty.Turn{Origin: pty.OriginOrchestrator, At: at.Add(-2 * time.Second), Orchestrator: pty.Sender{ID: "main", Machine: "station"}}
	if got := journalEvent(e, orch, "", "station"); got.Sender != "orchestrator:main" || got.Text != "go on" || !got.At.Equal(at) {
		t.Fatalf("orchestrator's prompt: %+v", got)
	}
	stale := orch
	stale.At = at.Add(-10 * time.Minute)
	if got := journalEvent(e, stale, "", "station"); got.Sender != "user" {
		t.Fatalf("an old orchestrator submit names this prompt: %+v", got)
	}
	if got := journalEvent(e, pty.Turn{Origin: pty.OriginUser, At: at}, "", "station"); got.Sender != "user" {
		t.Fatalf("typed prompt: %+v", got)
	}
}

func TestJournalEvent_ReplyFromTheHookOrTheTranscript(t *testing.T) {
	e := events.Event{Kind: events.KindStop, At: time.Now(), Data: []byte(`{"last_assistant_message":"all done"}`)}
	if got := journalEvent(e, pty.Turn{}, "", "station"); got.Reply() != "all done" {
		t.Fatalf("reply from the hook: %+v", got)
	}
	path := filepath.Join(t.TempDir(), "t.jsonl")
	os.WriteFile(path, []byte(`{"type":"assistant","message":{"role":"assistant","content":[{"type":"text","text":"from transcript"}]}}`+"\n"), 0o600)
	e.Data = []byte(`{"transcript_path":"` + path + `"}`)
	if got := journalEvent(e, pty.Turn{}, "", "station"); got.Reply() != "from transcript" {
		t.Fatalf("reply from the transcript: %+v", got)
	}
	e.Data = []byte(`{"transcript_path":"/nonexistent"}`)
	if got := journalEvent(e, pty.Turn{}, "", "station"); got.Reply() != "" {
		t.Fatalf("unreadable transcript: %+v", got)
	}
}

func TestJournalEvent_TheMatchedSendNamesThePrompt(t *testing.T) {
	at := time.Now()
	e := events.Event{Kind: events.KindUserPrompt, At: at, Data: []byte(`{"prompt":"hi"}`)}
	user := pty.Turn{Origin: pty.OriginUser, At: at}
	if got := journalEvent(e, user, "orchestrator:main", "station"); got.Sender != "orchestrator:main" {
		t.Fatalf("matched send: %+v", got)
	}
	other := pty.Turn{Origin: pty.OriginOrchestrator, At: at, Orchestrator: pty.Sender{ID: "main", Machine: "local:abcd"}}
	if got := journalEvent(e, other, "", "station"); got.Sender != "orchestrator:local:abcd/main" {
		t.Fatalf("another machine's orchestrator: %+v", got)
	}
}

// Review I4 and C1: a failed turn reads no transcript (its last text is
// the previous reply); a tool interrupted by the user ends the turn.
func TestJournalEvent_FailureAndInterrupt(t *testing.T) {
	path := filepath.Join(t.TempDir(), "t.jsonl")
	os.WriteFile(path, []byte(`{"type":"assistant","message":{"role":"assistant","content":[{"type":"text","text":"previous reply"}]}}`+"\n"), 0o600)
	e := events.Event{Kind: events.KindStopFailure, At: time.Now(), Data: []byte(`{"transcript_path":"` + path + `"}`)}
	if got := journalEvent(e, pty.Turn{}, "", "station"); got.Reply != nil {
		t.Fatalf("a failed turn took the previous reply: %q", got.Reply())
	}
	e = events.Event{Kind: events.KindPostToolFailure, At: time.Now(), Data: []byte(`{"is_interrupt":true}`)}
	if got := journalEvent(e, pty.Turn{}, "", "station"); got.Kind != events.KindUserInterrupt {
		t.Fatalf("interrupted tool: %+v", got)
	}
	e.Replayed = true
	if got := journalEvent(e, pty.Turn{}, "", "station"); !got.Replayed {
		t.Fatal("replayed flag lost")
	}
}
