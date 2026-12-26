package delivery

import (
	"strings"
	"testing"

	"github.com/rudie-verweij/reck-connect/daemon/internal/inbox"
)

func note(id string) inbox.Message {
	return inbox.Message{ID: id, Inbox: inbox.Personal(chatA), Sender: inbox.SenderReck, From: "Orchestrator",
		Title: "a note, no action needed", Body: "the API moved to v2", Status: inbox.NoteStatus}
}

// #363: a note never wakes or notifies a chat, also when it is all that is
// left by the time a gather for a real message ends.
func TestNote_AloneIsNeverTold(t *testing.T) {
	w := newWorld()
	p := newPane()
	w.panes[chatA] = p
	w.connected = true
	d := w.deliverer()
	w.pending[chatA] = []inbox.Message{issue("inb-1", "one")}
	d.Tell([]string{chatA})
	// The chat read inb-1 itself; then a note came.
	w.pending[chatA] = []inbox.Message{note("inb-2")}
	w.fire()
	if len(w.notices) != 0 || len(w.woken) != 0 || len(w.resumed) != 0 || p.text() != "" {
		t.Fatalf("a note alone: no notice, wake or typing; got %d notices, woken %v, resumed %v, typed %q",
			len(w.notices), w.woken, w.resumed, p.text())
	}
}

// A note that comes along with a real message is labelled a note, and
// needs no permission line of its own.
func TestNote_IsLabelledANote(t *testing.T) {
	ms := []inbox.Message{note("inb-2")}
	if got := summary(ms); got != "1 new: 1 note" {
		t.Errorf("summary = %q", got)
	}
	if _, ok := lineFor(ms, inbox.PermissionAsk); ok {
		t.Error("a note is the orchestrator's: no permission line")
	}
	typed := typedText(ms, inbox.PermissionAsk)
	if !strings.Contains(typed, "[reck note] inb-2") || !strings.Contains(typed, "Orchestrator") || !strings.Contains(typed, "the API moved to v2") {
		t.Errorf("typed text: %q", typed)
	}
}

// A note left unread after a notice does not switch the chat to typing.
func TestNote_UnreadNoteDoesNotForceTyping(t *testing.T) {
	w := newWorld()
	p := newPane()
	w.panes[chatA] = p
	w.connected = true
	d := w.deliverer()
	w.pending[chatA] = []inbox.Message{issue("inb-1", "one"), note("inb-2")}
	d.Tell([]string{chatA})
	w.fire()
	// The issue was read (or dropped out); the note is still unread.
	w.pending[chatA] = []inbox.Message{note("inb-2")}
	w.fire() // the read check
	if p.text() != "" {
		t.Fatalf("nothing is typed for a leftover note: %q", p.text())
	}
	d.mu.Lock()
	typeOnly := d.typeOnly[chatA]
	d.mu.Unlock()
	if typeOnly {
		t.Fatal("the chat keeps its channel")
	}
}
