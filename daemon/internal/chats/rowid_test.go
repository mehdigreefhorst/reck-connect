package chats

import (
	"testing"

	"github.com/rudie-verweij/reck-connect/daemon/internal/sessions"
	"github.com/rudie-verweij/reck-connect/proto"
)

// The chats table is keyed by the chat id the rest of Reck uses.
func TestSessionsChatRowIDIsTheChatID(t *testing.T) {
	e := sessions.Entry{SessionID: "sid-1", Kind: proto.PaneKindClaude}
	if got, want := sessions.ChatRowID("station", "p1", e), MakeID("station", "p1", "", "sid-1"); got != want {
		t.Fatalf("ChatRowID = %q, chat id = %q", got, want)
	}
}
