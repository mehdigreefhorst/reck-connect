package orchestrator

import (
	"strings"
	"testing"

	"github.com/rudie-verweij/reck-connect/daemon/internal/inbox"
)

const stationChat = "station|web|s:s-escape-fix"

func noteEnv(t *testing.T) *toolEnv {
	t.Helper()
	e := newToolEnv(t)
	st, err := inbox.Open(t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	e.tools.Inbox, e.tools.Orchestrator = st, "o1"
	return e
}

// #363: a message with no action is a note: it is not typed, so the chat
// is not woken and not attached; it waits in the chat's inbox.
func TestSendMessage_ANoteIsNotTyped(t *testing.T) {
	e := noteEnv(t)
	out, err := e.tools.SendMessageAs(ctx, stationChat, "the API moved to v2", SendHow{Note: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(e.station.calls) != 0 {
		t.Fatalf("a note types nothing: %v", e.station.calls)
	}
	got := e.tools.Inbox.Pending(stationChat)
	if len(got) != 1 || !inbox.IsNote(got[0]) || got[0].Body != "the API moved to v2" {
		t.Fatalf("the note waits in the chat's inbox: %+v", got)
	}
	if placed := e.tools.View.Placed(); len(placed) != 0 {
		t.Fatalf("a note places nothing: %v", placed)
	}
	if !strings.Contains(out, "read_inbox") {
		t.Fatalf("the result says how the chat finds it: %q", out)
	}
}

func TestSendMessage_ANoteToAnotherMachineIsRefused(t *testing.T) {
	e := noteEnv(t)
	if _, err := e.tools.SendMessageAs(ctx, "local:mbp|notes|s:s-mac-chat", "fyi", SendHow{Note: true}); err == nil {
		t.Fatal("notes are for chats on this machine")
	}
}

// interrupt reaches the backend; a note cannot interrupt.
func TestSendMessage_Interrupt(t *testing.T) {
	e := noteEnv(t)
	if _, err := e.tools.SendMessageAs(ctx, stationChat, "stop, do this", SendHow{Interrupt: true}); err != nil {
		t.Fatal(err)
	}
	if got := e.station.calls; len(got) != 1 || got[0] != `send! `+stationChat+` "stop, do this"` {
		t.Fatalf("an interrupting send: %v", got)
	}
	if _, err := e.tools.SendMessageAs(ctx, stationChat, "x", SendHow{Note: true, Interrupt: true}); err == nil {
		t.Fatal("a note cannot interrupt")
	}
	if _, err := e.tools.SendMessageAs(ctx, "local:mbp|notes|s:s-mac-chat", "x", SendHow{Interrupt: true}); err == nil {
		t.Fatal("interrupt is for chats on this machine")
	}
}

// attach_chat attaches a chat without a message and places it.
func TestAttachChat(t *testing.T) {
	e := noteEnv(t)
	out, err := e.tools.AttachChat(ctx, stationChat)
	if err != nil {
		t.Fatal(err)
	}
	if got := e.station.calls; len(got) != 1 || got[0] != "attach "+stationChat+" o1" {
		t.Fatalf("attach calls: %v", got)
	}
	if placed := e.tools.View.Placed(); len(placed) != 1 || placed[0] != stationChat {
		t.Fatalf("placed = %v", placed)
	}
	if !strings.Contains(out, "Attached") {
		t.Fatalf("result: %q", out)
	}
	if _, err := e.tools.AttachChat(ctx, "local:mbp|notes|s:s-mac-chat"); err == nil {
		t.Fatal("attach is for chats on this machine")
	}
	if _, err := e.tools.AttachChat(ctx, "station|web|s:s-old-work"); err == nil {
		t.Fatal("a closed chat cannot be attached")
	}
}

// A note to a closed chat is left for when it is resumed: no resume_chat.
func TestSendMessage_ANoteToAClosedChatWaits(t *testing.T) {
	e := noteEnv(t)
	if _, err := e.tools.SendMessageAs(ctx, "station|web|s:s-old-work", "fyi", SendHow{Note: true}); err != nil {
		t.Fatalf("a note needs no running chat: %v", err)
	}
	if n := len(e.tools.Inbox.Pending("station|web|s:s-old-work")); n != 1 {
		t.Fatalf("the note waits: %d", n)
	}
}
