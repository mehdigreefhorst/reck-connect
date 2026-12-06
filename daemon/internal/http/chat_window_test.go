package http

import (
	nethttp "net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"testing"

	"github.com/rudie-verweij/reck-connect/daemon/internal/sessions"
	"github.com/rudie-verweij/reck-connect/proto"
)

// GET /chats/window: a chat's messages and send_message calls between two
// times, so the app can show the turn a report is about (issue #281).
func TestChatWindowRoute(t *testing.T) {
	s, chatID := newServerWithClosedChat(t)
	fx, err := os.ReadFile(filepath.Join("..", "chats", "testdata", "turn.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	home := os.Getenv("HOME")
	tdir := filepath.Join(home, ".claude", "projects", sessions.EncodeCwd(home))
	if err := os.WriteFile(filepath.Join(tdir, chatFixtureSID+".jsonl"), fx, 0o600); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(newTestHandler(t, s))
	defer srv.Close()

	var w proto.ChatWindowResponse
	getJSON(t, srv.URL+"/chats/window?chat="+url.QueryEscape(chatID)+"&since=2026-12-06T10:00:00Z&until=2026-12-06T10:05:00Z", &w)
	if len(w.Messages) != 3 || w.Messages[0].Text != "Fix the login timeout" || w.Messages[2].Text != "Fixed: the timeout is now 30 minutes." {
		t.Fatalf("messages = %+v", w.Messages)
	}
	if len(w.Sends) != 1 || w.Sends[0].Chat != "station|web|s:x" {
		t.Fatalf("sends = %+v", w.Sends)
	}
	var bySession proto.ChatWindowResponse
	getJSON(t, srv.URL+"/chats/window?session="+chatFixtureSID+"&until=2026-12-06T09:55:00Z", &bySession)
	if len(bySession.Messages) != 2 || bySession.Messages[0].Text != "An older prompt" {
		t.Fatalf("by session = %+v", bySession.Messages)
	}

	for _, q := range []string{"", "chat=" + url.QueryEscape(chatID) + "&since=yesterday", "chat=" + url.QueryEscape(chatID) + "&until=x"} {
		resp := mustGet(t, srv.URL+"/chats/window?"+q)
		if resp.StatusCode != nethttp.StatusBadRequest {
			t.Errorf("window?%s: want 400, got %d", q, resp.StatusCode)
		}
		resp.Body.Close()
	}
	resp := mustGet(t, srv.URL+"/chats/window?chat="+url.QueryEscape("station|p1|s:nope"))
	if resp.StatusCode != nethttp.StatusNotFound {
		t.Errorf("unknown chat: want 404, got %d", resp.StatusCode)
	}
	resp.Body.Close()
}
