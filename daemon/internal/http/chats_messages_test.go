package http

import (
	nethttp "net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"

	"github.com/rudie-verweij/reck-connect/proto"
)

func TestChatsMessages(t *testing.T) {
	s, chatID := newServerWithClosedChat(t)
	srv := httptest.NewServer(newTestHandler(t, s))
	defer srv.Close()

	var got proto.ChatMessagesResponse
	getJSON(t, srv.URL+"/chats/messages?from=2026-12-01T00:00:00Z&to=2026-12-02T00:00:00Z", &got)
	if len(got.Messages) != 4 || got.Truncated || got.NextFrom != "" {
		t.Fatalf("the fixture's four messages: %+v", got)
	}
	m := got.Messages[0]
	if m.ChatID != chatID || m.ProjectID != "p1" || m.ChatName == "" || m.Role != "user" || m.At != "2026-12-01T10:00:00Z" {
		t.Fatalf("fields: %+v", m)
	}

	getJSON(t, srv.URL+"/chats/messages?from=2026-12-01T00:00:00Z&to=2026-12-02T00:00:00Z&limit=1&role=assistant&project=p1&chat="+url.QueryEscape(chatID), &got)
	if len(got.Messages) != 1 || got.Messages[0].Role != "assistant" || !got.Truncated || got.NextFrom <= got.Messages[0].At {
		t.Fatalf("filtered and limited: %+v", got)
	}

	for query, want := range map[string]int{
		"":               400, // from is required
		"from=yesterday": 400,
		"from=2026-12-02T00:00:00Z&to=2026-12-01T00:00:00Z":                     400,
		"from=2026-10-01T00:00:00Z&to=2026-12-01T00:00:00Z":                     400, // over 31 days
		"from=2026-12-01T00:00:00Z&role=tool":                                   400,
		"from=2026-12-01T00:00:00Z&limit=0":                                     400,
		"from=2026-12-01T00:00:00Z&limit=x":                                     400,
		"from=2026-12-01T00:00:00Z&project=..%2Fetc":                            400,
		"from=2026-12-01T00:00:00Z&project=__reck_orchestrator__":               400,
		"from=2026-12-01T00:00:00Z&chat=garbage":                                400,
		"from=2026-12-01T00:00:00Z&chat=" + url.QueryEscape("local:abc|p1|s:x"): 400,
	} {
		resp := mustGet(t, srv.URL+"/chats/messages?"+query)
		if resp.StatusCode != want {
			t.Errorf("messages?%s: want %d, got %d", query, want, resp.StatusCode)
		}
		resp.Body.Close()
	}
}

// A read that runs out of time is a 503, never a partial list.
func TestChatsMessages_TimeoutIs503(t *testing.T) {
	old := messagesTimeout
	messagesTimeout = time.Nanosecond
	defer func() { messagesTimeout = old }()
	s, _ := newServerWithClosedChat(t)
	srv := httptest.NewServer(newTestHandler(t, s))
	defer srv.Close()
	resp := mustGet(t, srv.URL+"/chats/messages?from=2026-12-01T00:00:00Z&to=2026-12-02T00:00:00Z")
	resp.Body.Close()
	if resp.StatusCode != nethttp.StatusServiceUnavailable {
		t.Fatalf("want 503, got %d", resp.StatusCode)
	}
}

// Chat content: only with the daemon's token.
func TestChatsMessages_NeedsTheToken(t *testing.T) {
	s, _ := newServerWithClosedChat(t)
	ensureTestDaemonToken(t)
	srv := httptest.NewServer(s.Router())
	defer srv.Close()
	resp := mustGet(t, srv.URL+"/chats/messages?from=2026-12-01T00:00:00Z")
	resp.Body.Close()
	if resp.StatusCode != nethttp.StatusUnauthorized {
		t.Fatalf("without a token: want 401, got %d", resp.StatusCode)
	}
}
