package http

import (
	nethttp "net/http"
	"strings"
	"testing"

	"github.com/rudie-verweij/reck-connect/daemon/internal/inbox"
	"github.com/rudie-verweij/reck-connect/proto"
)

func TestInboxSenders_DirectKeyReachesAnyChat(t *testing.T) {
	s, srv, chatID := adminServer(t)
	var made proto.InboxSenderCreated
	if code := doJSON(t, "POST", srv.URL+"/inboxes/senders", `{"label":"CyborgStudio forge","any_chat":true}`, &made); code != 200 {
		t.Fatalf("create: %d", code)
	}
	if !strings.HasPrefix(made.Key, "rk_") || made.ID == "" || len(made.Scopes) != 1 || made.Scopes[0] != inbox.PersonalAny {
		t.Fatalf("created: %+v", made)
	}
	if _, err := s.Inbox.Post(inbox.Personal(chatID), made.Key, proto.InboxPostRequest{From: "forge", Title: "page done"}); err != nil {
		t.Errorf("direct key cannot post to a chat: %v", err)
	}
	if _, err := s.Inbox.Post("git-hub", made.Key, proto.InboxPostRequest{From: "forge", Title: "x"}); err == nil {
		t.Error("a direct-only key posts to a named inbox")
	}
	if snd := s.Inbox.Senders(); len(snd) != 1 || snd[0].Owner != "" {
		t.Errorf("a user key has no orchestrator owner: %+v", snd)
	}

	if code := doJSON(t, "POST", srv.URL+"/inboxes/senders/revoke", `{"id":"`+made.ID+`"}`, nil); code != 204 {
		t.Fatalf("revoke: %d", code)
	}
	if _, err := s.Inbox.Post(inbox.Personal(chatID), made.Key, proto.InboxPostRequest{From: "forge", Title: "again"}); err == nil {
		t.Error("revoked key still posts")
	}
	if code := doJSON(t, "POST", srv.URL+"/inboxes/senders/revoke", `{"id":"`+made.ID+`"}`, nil); code != 404 {
		t.Errorf("revoking twice: want 404, got %d", code)
	}
}

func TestInboxSenders_NamedScopesAndRefusals(t *testing.T) {
	s, srv, _ := adminServer(t)
	_ = s.Inbox.CreateInboxFor("git-hub", "main")
	var made proto.InboxSenderCreated
	if code := doJSON(t, "POST", srv.URL+"/inboxes/senders", `{"label":"hub","inboxes":["git-hub"]}`, &made); code != 200 || len(made.Scopes) != 1 || made.Scopes[0] != "git-hub" {
		t.Fatalf("named: %d %+v", code, made)
	}
	for body, want := range map[string]int{
		`{"label":"x"}`:                                                400, // scopes nothing
		`{"label":"   ","any_chat":true}`:                              400,
		`{"label":"","any_chat":true}`:                                 400,
		`{"label":"a\nb","any_chat":true}`:                             400,
		`{"label":"` + strings.Repeat("a", 101) + `","any_chat":true}`: 400,
		`{"label":"x","inboxes":["nope"]}`:                             404,
		`{"label":"x","inboxes":["@abc"]}`:                             400,
	} {
		if code := doJSON(t, "POST", srv.URL+"/inboxes/senders", body, nil); code != want {
			t.Errorf("%s: want %d, got %d", body, want, code)
		}
	}
	if code := doJSON(t, "POST", srv.URL+"/inboxes/senders/revoke", `{"id":"snd-nope"}`, nil); code != 404 {
		t.Errorf("unknown id: %d", code)
	}
}

func TestInboxSenders_DirectKeyThroughThePostRoute(t *testing.T) {
	s, srv, chatID := adminServer(t)
	var made proto.InboxSenderCreated
	if code := doJSON(t, "POST", srv.URL+"/inboxes/senders", `{"label":"forge","any_chat":true}`, &made); code != 200 {
		t.Fatalf("create: %d", code)
	}
	sid := chatID[strings.LastIndex(chatID, ":")+1:]
	post := func(name string) int {
		req, _ := nethttp.NewRequest("POST", srv.URL+"/inbox/"+name, strings.NewReader(`{"from":"forge","title":"page done","ref":"page:1"}`))
		req.Header.Set("Authorization", "Bearer "+made.Key)
		req.Header.Set("Content-Type", "application/json")
		resp, err := nethttp.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return resp.StatusCode
	}
	if code := post("@" + sid); code != 202 {
		t.Errorf("owning chat by bare session id: want 202, got %d", code)
	}
	if n := len(s.Inbox.Pending(chatID)); n != 1 {
		t.Errorf("the chat has %d pending, want 1", n)
	}
	if code := post("@33333333-3333-4333-8333-333333333333"); code != 401 {
		t.Errorf("a session that never existed: want 401, got %d", code)
	}
}
