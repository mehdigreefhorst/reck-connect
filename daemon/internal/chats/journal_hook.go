package chats

import (
	"encoding/json"
	"time"

	"github.com/rudie-verweij/reck-connect/daemon/internal/events"
	"github.com/rudie-verweij/reck-connect/daemon/internal/journal"
	"github.com/rudie-verweij/reck-connect/daemon/internal/pty"
)

// submitWindow: a prompt hook belongs to the orchestrator's submit only
// that soon after it (the hook follows the Enter within moments).
const submitWindow = time.Minute

// NewJournalHook returns the pane-event callback that records each chat's
// prompts, replies and turns in the journal.
func NewJournalHook(j *journal.Journal, machine string) func(p *pty.Pane, e events.Event) {
	return func(p *pty.Pane, e events.Event) {
		session, _ := p.CurrentSession()
		if session == "" {
			return // not a Claude chat with a session: nothing to key it by
		}
		var last pty.Turn
		if e.Kind == events.KindUserPrompt {
			last = p.LastTurn()
		}
		j.Event(MakeID(machine, p.ProjectID, p.ID, session), journalEvent(e, last))
	}
}

// journalEvent is e as the journal records it. last is the pane's last
// submit (for a prompt): the orchestrator's when it submitted just before.
func journalEvent(e events.Event, last pty.Turn) journal.Event {
	at := e.At
	if at.IsZero() {
		at = time.Now()
	}
	out := journal.Event{Kind: e.Kind, At: at}
	var h struct {
		Prompt         string `json:"prompt"`
		LastAssistant  string `json:"last_assistant_message"`
		TranscriptPath string `json:"transcript_path"`
	}
	_ = json.Unmarshal(e.Data, &h)
	switch e.Kind {
	case events.KindUserPrompt:
		out.Text, out.Sender = h.Prompt, "user"
		if last.Origin == pty.OriginOrchestrator && at.Sub(last.At) < submitWindow && last.Orchestrator.ID != "" {
			out.Sender = "orchestrator:" + last.Orchestrator.ID
		}
	case events.KindStop, events.KindStopFailure:
		out.Text = h.LastAssistant
		if out.Text == "" && h.TranscriptPath != "" {
			out.Text, _ = LastAssistantText(h.TranscriptPath)
		}
	}
	return out
}

// BothPaneEvents calls each callback in order (Manager.OnPaneEvent holds one).
func BothPaneEvents(cbs ...func(*pty.Pane, events.Event)) func(*pty.Pane, events.Event) {
	return func(p *pty.Pane, e events.Event) {
		for _, cb := range cbs {
			if cb != nil {
				cb(p, e)
			}
		}
	}
}
