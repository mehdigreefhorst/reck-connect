package chats

import (
	"encoding/json"
	"strings"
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
		typedBy, fresh := "", false
		if e.Kind == events.KindUserPrompt {
			last = p.LastTurn()
			typedBy, _ = p.TypedBy(promptOf(e), e.At)
			fresh = p.OpenTurns() <= 1
		}
		je := journalEvent(e, last, typedBy, machine)
		je.Fresh = fresh
		j.Event(MakeID(machine, p.ProjectID, p.ID, session), je)
	}
}

func promptOf(e events.Event) string {
	var h struct {
		Prompt string `json:"prompt"`
	}
	_ = json.Unmarshal(e.Data, &h)
	return h.Prompt
}

// journalEvent is e as the journal records it. For a prompt, typedBy is
// the sender of the send Reck typed with its text ("" none); else last,
// the pane's last submit, names the orchestrator when it submitted just
// before.
func journalEvent(e events.Event, last pty.Turn, typedBy, machine string) journal.Event {
	at := e.At
	if at.IsZero() {
		at = time.Now()
	}
	out := journal.Event{Kind: e.Kind, At: at, Replayed: e.Replayed}
	var h struct {
		Prompt         string `json:"prompt"`
		LastAssistant  string `json:"last_assistant_message"`
		TranscriptPath string `json:"transcript_path"`
		IsInterrupt    bool   `json:"is_interrupt"`
	}
	_ = json.Unmarshal(e.Data, &h)
	switch e.Kind {
	case events.KindUserPrompt:
		out.Text, out.Sender = h.Prompt, "user"
		switch {
		case typedBy != "":
			// A send names its orchestrator with its machine; this
			// machine's own is orchestrator:<id>.
			out.Sender = strings.Replace(typedBy, "orchestrator:"+machine+"/", "orchestrator:", 1)
		case last.Origin == pty.OriginOrchestrator && at.Sub(last.At) < submitWindow && last.Orchestrator.ID != "":
			out.Sender = OrchestratorSender(last.Orchestrator, machine)
		}
	case events.KindPostToolFailure:
		if h.IsInterrupt {
			out.Kind = events.KindUserInterrupt
		}
	case events.KindStop:
		reply, path := h.LastAssistant, h.TranscriptPath
		out.Reply = func() string {
			if reply == "" && path != "" {
				reply, _ = LastAssistantText(path)
			}
			return reply
		}
	case events.KindStopFailure:
		// The transcript's last text is the previous turn's reply here.
		if reply := h.LastAssistant; reply != "" {
			out.Reply = func() string { return reply }
		}
	}
	return out
}

// OrchestratorSender names an orchestrator as a message's sender:
// orchestrator:<id>, or orchestrator:<machine>/<id> for another machine's.
func OrchestratorSender(o pty.Sender, machine string) string {
	if o.Machine != "" && o.Machine != machine {
		return "orchestrator:" + o.Machine + "/" + o.ID
	}
	return "orchestrator:" + o.ID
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
