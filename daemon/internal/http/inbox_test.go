package http

import (
	"encoding/json"
	"io"
	nethttp "net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/rudie-verweij/reck-connect/daemon/internal/inbox"
	"github.com/rudie-verweij/reck-connect/proto"
)

// inboxServer is a daemon with inbox "issues" and a sender key for it,
// served without the test wrapper that adds the daemon bearer: senders
// never have it.
func inboxServer(t *testing.T) (*Server, *httptest.Server, string) {
	t.Helper()
	s, _ := newServerWithReporting(t)
	st, err := inbox.Open(t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	if err := st.CreateInbox("issues"); err != nil {
		t.Fatal(err)
	}
	key, _, err := st.AddSender("hub", []string{"issues"})
	if err != nil {
		t.Fatal(err)
	}
	s.Inbox = st
	ensureTestDaemonToken(t)
	srv := httptest.NewServer(s.Router())
	t.Cleanup(srv.Close)
	return s, srv, key
}

func postInbox(t *testing.T, url, key, body string) (*nethttp.Response, string) {
	t.Helper()
	req, _ := nethttp.NewRequest("POST", url, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	if key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	resp, err := nethttp.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp, string(b)
}

const issueBody = `{"from":"hub","title":"Issue #42 assigned","body":"Fix the login","url":"http://git.local/42","ref":"issue:42:assigned"}`

func TestInboxPost_AcceptsThenDedupes(t *testing.T) {
	s, srv, key := inboxServer(t)
	resp, body := postInbox(t, srv.URL+"/inbox/issues", key, issueBody)
	var first proto.InboxPostResponse
	if resp.StatusCode != 202 || json.Unmarshal([]byte(body), &first) != nil || first.ID != "inb-1" || first.Duplicate {
		t.Fatalf("post: %d %s", resp.StatusCode, body)
	}
	resp, body = postInbox(t, srv.URL+"/inbox/issues", key, issueBody)
	var again proto.InboxPostResponse
	if resp.StatusCode != 200 || json.Unmarshal([]byte(body), &again) != nil || again.ID != first.ID || !again.Duplicate {
		t.Fatalf("a duplicate answers 200 with the first id: %d %s", resp.StatusCode, body)
	}
	if got := s.Inbox.Messages("issues", 5); len(got) != 1 || got[0].Title != "Issue #42 assigned" {
		t.Errorf("stored: %+v", got)
	}
}

func TestInboxPost_Refusals(t *testing.T) {
	s, srv, key := inboxServer(t)
	cases := []struct {
		name, path, key, body string
		want                  int
	}{
		{"unknown inbox", "/inbox/nope", key, issueBody, 401},
		{"wrong key", "/inbox/issues", "rk_wrong", issueBody, 401},
		{"no key", "/inbox/issues", "", issueBody, 401},
		{"no key, bad body: the key is checked first", "/inbox/issues", "", `{"from":`, 401},
		{"the daemon bearer is not a sender key", "/inbox/issues", os.Getenv("DAEMON_TOKEN"), issueBody, 401},
		{"bad json", "/inbox/issues", key, `{"from":`, 400},
		{"unknown field", "/inbox/issues", key, `{"from":"hub","title":"t","sender":"x"}`, 400},
		{"missing title", "/inbox/issues", key, `{"from":"hub"}`, 400},
		{"bad name", "/inbox/Issues", key, issueBody, 401},
		{"nested path", "/inbox/issues/x", key, issueBody, 401},
	}
	for _, c := range cases {
		resp, body := postInbox(t, srv.URL+c.path, c.key, c.body)
		if resp.StatusCode != c.want {
			t.Errorf("%s: want %d, got %d %s", c.name, c.want, resp.StatusCode, body)
		}
	}
	if _, body := postInbox(t, srv.URL+"/inbox/issues", key, `{"from":"hub"}`); !strings.Contains(body, "title") {
		t.Errorf("a 400 names the field: %s", body)
	}

	_ = s.Inbox.SetPaused("issues", true)
	if resp, _ := postInbox(t, srv.URL+"/inbox/issues", key, issueBody); resp.StatusCode != 423 {
		t.Errorf("paused: want 423, got %d", resp.StatusCode)
	}
	_ = s.Inbox.SetPaused("issues", false)
	for i := 0; i < inbox.PerMinute; i++ {
		postInbox(t, srv.URL+"/inbox/issues", key, `{"from":"hub","title":"burst"}`)
	}
	resp, _ := postInbox(t, srv.URL+"/inbox/issues", key, `{"from":"hub","title":"one too many"}`)
	if resp.StatusCode != 429 || resp.Header.Get("Retry-After") == "" {
		t.Errorf("over the limit: want 429 with Retry-After, got %d %q", resp.StatusCode, resp.Header.Get("Retry-After"))
	}
}

// The route takes only loopback callers: the daemon listens on every
// interface for the satellite, so the handler checks this itself.
func TestInboxPost_LoopbackOnly(t *testing.T) {
	s, _, key := inboxServer(t)
	req := httptest.NewRequest("POST", "/inbox/issues", strings.NewReader(issueBody))
	req.RemoteAddr = "192.168.1.20:51000"
	req.Header.Set("Authorization", "Bearer "+key)
	rec := httptest.NewRecorder()
	s.Router().ServeHTTP(rec, req)
	if rec.Code != 403 {
		t.Errorf("a caller from the network: want 403, got %d %s", rec.Code, rec.Body)
	}
	if got := s.Inbox.Messages("issues", 5); len(got) != 0 {
		t.Errorf("nothing may be stored: %+v", got)
	}
}

// A sender key opens its inbox route and nothing else.
func TestInboxPost_SenderKeyIsNotTheDaemonBearer(t *testing.T) {
	_, srv, key := inboxServer(t)
	for _, path := range []string{"/chats", "/projects", "/chats/reports"} {
		req, _ := nethttp.NewRequest("GET", srv.URL+path, nil)
		req.Header.Set("Authorization", "Bearer "+key)
		resp, err := nethttp.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != 401 {
			t.Errorf("GET %s with a sender key: want 401, got %d", path, resp.StatusCode)
		}
	}
	if resp, _ := postInbox(t, srv.URL+"/chats/send", key, `{"chat_id":"x","text":"y"}`); resp.StatusCode != 401 {
		t.Errorf("POST /chats/send with a sender key: want 401, got %d", resp.StatusCode)
	}
}

// Every chat has a personal inbox, @<session id>, for a direct key.
func TestInboxPost_PersonalInbox(t *testing.T) {
	s, srv, issuesKey := inboxServer(t)
	pane, ok := s.Manager.PaneByID(s.Manager.PanesInProject("p1")[0].ID)
	if !ok {
		t.Fatal("no pane")
	}
	sid, _ := pane.CurrentSession()
	chatID := s.machineID() + "|p1|s:" + sid
	direct, _, err := s.Inbox.AddSender("ops", []string{inbox.PersonalAny})
	if err != nil {
		t.Fatal(err)
	}
	if resp, body := postInbox(t, srv.URL+"/inbox/@"+sid, direct, issueBody); resp.StatusCode != 202 {
		t.Fatalf("personal inbox: %d %s", resp.StatusCode, body)
	}
	if got := s.Inbox.Messages(inbox.Personal(chatID), 5); len(got) != 1 {
		t.Errorf("stored under the chat's id: %+v", got)
	}
	if resp, _ := postInbox(t, srv.URL+"/inbox/@"+sid, issuesKey, issueBody); resp.StatusCode != 401 {
		t.Errorf("a named-inbox key on a personal inbox: want 401, got %d", resp.StatusCode)
	}
	if resp, _ := postInbox(t, srv.URL+"/inbox/@33333333-3333-4333-8333-333333333333", direct, issueBody); resp.StatusCode != 401 {
		t.Errorf("a chat that does not exist: want 401, got %d", resp.StatusCode)
	}
}

func TestInboxPost_NoStoreIs503(t *testing.T) {
	s, srv, key := inboxServer(t)
	s.Inbox = nil
	if resp, _ := postInbox(t, srv.URL+"/inbox/issues", key, issueBody); resp.StatusCode != 503 {
		t.Errorf("no store: want 503, got %d", resp.StatusCode)
	}
}
