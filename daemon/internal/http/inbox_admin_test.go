package http

import (
	"net/http/httptest"
	"testing"
	"time"

	"github.com/rudie-verweij/reck-connect/daemon/internal/chats"
	"github.com/rudie-verweij/reck-connect/daemon/internal/delivery"
	"github.com/rudie-verweij/reck-connect/daemon/internal/inbox"
	"github.com/rudie-verweij/reck-connect/proto"
)

func adminServer(t *testing.T) (*Server, *httptest.Server, string) {
	t.Helper()
	s, pane := newServerWithReporting(t)
	st, err := inbox.Open(t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	s.Inbox, s.InboxHub, s.Machine = st, delivery.NewHub(time.Now), "station"
	srv := httptest.NewServer(newTestHandler(t, s))
	t.Cleanup(srv.Close)
	sid, _ := pane.CurrentSession()
	return s, srv, chats.MakeID("station", pane.ProjectID, pane.ID, sid)
}

func TestInboxAdmin_ListSubscribeAndLog(t *testing.T) {
	s, srv, chatID := adminServer(t)
	_ = s.Inbox.CreateInboxFor("git-hub", "first")
	key, _, _ := s.Inbox.AddSender("hub", []string{"git-hub"})
	body := `{"inbox":"git-hub","chat_id":"` + chatID + `"}`
	if code := doJSON(t, "POST", srv.URL+"/inboxes/subscribe", body, nil); code != 204 {
		t.Fatalf("subscribe: %d", code)
	}
	first, _ := s.Inbox.Post("git-hub", key, proto.InboxPostRequest{From: "hub", Title: "one"})
	second, _ := s.Inbox.Post("git-hub", key, proto.InboxPostRequest{From: "hub", Title: "two"})
	_ = s.Inbox.MarkRead(chatID, []inbox.Message{{ID: first.ID, Inbox: "git-hub"}})
	_, _ = s.Inbox.PostInternal(inbox.Personal(chatID), inbox.Message{From: "web / x", Title: "finished"})

	var list proto.InboxesResponse
	if code := doJSON(t, "GET", srv.URL+"/inboxes", "", &list); code != 200 || len(list.Inboxes) != 2 {
		t.Fatalf("list: %d %+v", code, list)
	}
	gh := list.Inboxes[0]
	if gh.Name != "git-hub" || gh.Owner != "first" || gh.Messages != 2 || gh.Last == nil || gh.Last.Title != "two" ||
		len(gh.Subscribers) != 1 || gh.Subscribers[0].Unread != 1 || gh.Subscribers[0].ReadUpTo != first.ID ||
		gh.Subscribers[0].Permission != "ask" || gh.Subscribers[0].Name == "" {
		t.Errorf("named inbox: %+v", gh)
	}
	if p := list.Inboxes[1]; !p.Personal || p.Name != inbox.Personal(chatID) || len(p.Subscribers) != 1 || p.Subscribers[0].Unread != 1 {
		t.Errorf("personal inbox: %+v", p)
	}

	var log proto.InboxMessagesResponse
	if code := doJSON(t, "GET", srv.URL+"/inboxes/messages?inbox=git-hub&limit=10", "", &log); code != 200 || len(log.Entries) != 2 {
		t.Fatalf("log: %d %+v", code, log)
	}
	if e := log.Entries[0]; e.Message.ID != second.ID || len(e.UnreadBy) != 1 || len(e.ReadBy) != 0 {
		t.Errorf("newest first, unread: %+v", e)
	}
	if e := log.Entries[1]; len(e.ReadBy) != 1 || e.ReadBy[0] != chatID {
		t.Errorf("read: %+v", e)
	}

	if code := doJSON(t, "POST", srv.URL+"/inboxes/unsubscribe", body, nil); code != 204 || len(s.Inbox.Inbox("git-hub").Subscribers) != 0 {
		t.Errorf("unsubscribe: %d", code)
	}
}

func TestInboxAdmin_PermissionAndRefusals(t *testing.T) {
	s, srv, chatID := adminServer(t)
	_ = s.Inbox.CreateInbox("git-hub")
	if code := doJSON(t, "POST", srv.URL+"/inboxes/permission", `{"chat_id":"`+chatID+`","mode":"act"}`, nil); code != 204 || s.Inbox.Permission(chatID) != inbox.PermissionAct {
		t.Errorf("permission: %d", code)
	}
	for name, c := range map[string]struct {
		method, path, body string
		want               int
	}{
		"bad mode":       {"POST", "/inboxes/permission", `{"chat_id":"` + chatID + `","mode":"always"}`, 400},
		"unknown chat":   {"POST", "/inboxes/subscribe", `{"inbox":"git-hub","chat_id":"station|p1|s:nope"}`, 404},
		"unknown inbox":  {"POST", "/inboxes/subscribe", `{"inbox":"nope","chat_id":"` + chatID + `"}`, 404},
		"unknown field":  {"POST", "/inboxes/subscribe", `{"inbox":"git-hub","chat":"x"}`, 400},
		"log of nothing": {"GET", "/inboxes/messages?inbox=nope", "", 404},
	} {
		if got := doJSON(t, c.method, srv.URL+c.path, c.body, nil); got != c.want {
			t.Errorf("%s: want %d, got %d", name, c.want, got)
		}
	}
}

func TestInboxAdmin_NeedsTheBearer(t *testing.T) {
	s, _, _ := adminServer(t)
	raw := httptest.NewServer(s.Router())
	defer raw.Close()
	if code := doJSON(t, "GET", raw.URL+"/inboxes", "", nil); code != 401 {
		t.Errorf("no bearer: %d", code)
	}
}

// A report's turn start reaches the app with the message (issue #281).
func TestInboxAdmin_LogCarriesTurnAt(t *testing.T) {
	s, srv, chatID := adminServer(t)
	turn := time.Date(2026, 12, 6, 10, 0, 0, 0, time.UTC)
	_, _ = s.Inbox.PostInternal(inbox.Personal(chatID), inbox.Message{From: "web / x", Title: "finished", TurnAt: turn})
	_, _ = s.Inbox.PostInternal(inbox.Personal(chatID), inbox.Message{From: "web / y", Title: "finished"})
	var log proto.InboxMessagesResponse
	if code := doJSON(t, "GET", srv.URL+"/inboxes/messages?inbox="+inbox.Personal(chatID), "", &log); code != 200 || len(log.Entries) != 2 {
		t.Fatalf("log: %d %+v", code, log)
	}
	if got := log.Entries[1].Message.TurnAt; got != "2026-12-06T10:00:00Z" {
		t.Errorf("turn_at = %q", got)
	}
	if got := log.Entries[0].Message.TurnAt; got != "" {
		t.Errorf("no turn: turn_at = %q, want empty", got)
	}
}
