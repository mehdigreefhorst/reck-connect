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
	if got := journalEvent(e, orch); got.Sender != "orchestrator:main" || got.Text != "go on" || !got.At.Equal(at) {
		t.Fatalf("orchestrator's prompt: %+v", got)
	}
	stale := orch
	stale.At = at.Add(-10 * time.Minute)
	if got := journalEvent(e, stale); got.Sender != "user" {
		t.Fatalf("an old orchestrator submit names this prompt: %+v", got)
	}
	if got := journalEvent(e, pty.Turn{Origin: pty.OriginUser, At: at}); got.Sender != "user" {
		t.Fatalf("typed prompt: %+v", got)
	}
}

func TestJournalEvent_ReplyFromTheHookOrTheTranscript(t *testing.T) {
	e := events.Event{Kind: events.KindStop, At: time.Now(), Data: []byte(`{"last_assistant_message":"all done"}`)}
	if got := journalEvent(e, pty.Turn{}); got.Text != "all done" {
		t.Fatalf("reply from the hook: %+v", got)
	}
	path := filepath.Join(t.TempDir(), "t.jsonl")
	os.WriteFile(path, []byte(`{"type":"assistant","message":{"role":"assistant","content":[{"type":"text","text":"from transcript"}]}}`+"\n"), 0o600)
	e.Data = []byte(`{"transcript_path":"` + path + `"}`)
	if got := journalEvent(e, pty.Turn{}); got.Text != "from transcript" {
		t.Fatalf("reply from the transcript: %+v", got)
	}
	e.Data = []byte(`{"transcript_path":"/nonexistent"}`)
	if got := journalEvent(e, pty.Turn{}); got.Text != "" {
		t.Fatalf("unreadable transcript: %+v", got)
	}
}
