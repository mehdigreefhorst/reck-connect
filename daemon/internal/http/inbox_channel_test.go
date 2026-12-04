package http

import (
	"encoding/json"
	"io"
	nethttp "net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/rudie-verweij/reck-connect/daemon/internal/chats"
	"github.com/rudie-verweij/reck-connect/daemon/internal/delivery"
	"github.com/rudie-verweij/reck-connect/daemon/internal/inbox"
	"github.com/rudie-verweij/reck-connect/proto"
)

func channelServer(t *testing.T) (*Server, *httptest.Server, string, string) {
	t.Helper()
	s, pane := newServerWithReporting(t)
	st, err := inbox.Open(t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	s.Inbox, s.InboxHub, s.Machine = st, delivery.NewHub(time.Now), "station"
	srv := httptest.NewServer(s.Router())
	t.Cleanup(srv.Close)
	sid, _ := pane.CurrentSession()
	return s, srv, pane.ID, chats.MakeID("station", pane.ProjectID, pane.ID, sid)
}

// postChannel posts to a channel route, signed with secret ("" unsigned).
func postChannel(t *testing.T, srv *httptest.Server, path, secret string) (int, []byte) {
	t.Helper()
	req, _ := nethttp.NewRequest("POST", srv.URL+path, nil)
	if secret != "" {
		sig, ts, nonce := signHookRequest(t, secret, "POST", path, nil)
		req.Header.Set(HookAuthHeaderSig, sig)
		req.Header.Set(HookAuthHeaderTs, ts)
		req.Header.Set(HookAuthHeaderNonce, nonce)
	}
	resp, err := nethttp.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, b
}

func TestInboxRead_ReturnsThePanesUnreadAndMarksThem(t *testing.T) {
	s, srv, paneID, chatID := channelServer(t)
	pane, _ := s.Manager.PaneByID(paneID)
	if _, err := s.Inbox.PostInternal(inbox.Personal(chatID), inbox.Message{From: "web / fix", Title: "finished", SenderChat: "station|web|s:x", Status: "finished"}); err != nil {
		t.Fatal(err)
	}
	path := "/panes/" + paneID + "/inbox/read"
	code, body := postChannel(t, srv, path, pane.HookSecret)
	var got proto.InboxReadResponse
	if code != 200 || json.Unmarshal(body, &got) != nil {
		t.Fatalf("read: %d %s", code, body)
	}
	if len(got.Messages) != 1 || got.Messages[0].Inbox != "report" || got.Messages[0].SenderChat != "station|web|s:x" || got.Permission != "ask" {
		t.Fatalf("read: %+v", got)
	}
	if p := s.Inbox.Pending(chatID); len(p) != 0 {
		t.Errorf("read messages are marked read: %d left", len(p))
	}
	if code, _ := postChannel(t, srv, path, ""); code != 401 {
		t.Errorf("unsigned: want 401, got %d", code)
	}
	if code, _ := postChannel(t, srv, path, "0000"); code != 401 {
		t.Errorf("another secret: want 401, got %d", code)
	}
	if code, _ := postChannel(t, srv, "/panes/nope/inbox/read", pane.HookSecret); code != 404 {
		t.Errorf("unknown pane: want 404, got %d", code)
	}
}

func TestInboxWait_HandsTheNoticeToThePoll(t *testing.T) {
	s, srv, paneID, _ := channelServer(t)
	pane, _ := s.Manager.PaneByID(paneID)
	done := make(chan proto.InboxWaitResponse)
	go func() {
		_, body := postChannel(t, srv, "/panes/"+paneID+"/inbox/wait", pane.HookSecret)
		var got proto.InboxWaitResponse
		_ = json.Unmarshal(body, &got)
		done <- got
	}()
	deadline := time.Now().Add(3 * time.Second)
	for !s.InboxHub.Connected(paneID) && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if err := s.InboxHub.Notify(paneID, delivery.Notice{Content: "2 new", Meta: map[string]string{"count": "2"}}); err != nil {
		t.Fatal(err)
	}
	select {
	case got := <-done:
		if len(got.Notices) != 1 || got.Notices[0].Content != "2 new" || got.Notices[0].Meta["count"] != "2" {
			t.Fatalf("poll: %+v", got)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("the poll never returned")
	}
}

func TestInboxChannel_LoopbackOnlyAndNeedsNoBearer(t *testing.T) {
	s, _, paneID, _ := channelServer(t)
	pane, _ := s.Manager.PaneByID(paneID)
	path := "/panes/" + paneID + "/inbox/read"
	req := httptest.NewRequest("POST", path, nil)
	req.RemoteAddr = "192.168.1.20:5000"
	sig, ts, nonce := signHookRequest(t, pane.HookSecret, "POST", path, nil)
	req.Header.Set(HookAuthHeaderSig, sig)
	req.Header.Set(HookAuthHeaderTs, ts)
	req.Header.Set(HookAuthHeaderNonce, nonce)
	rec := httptest.NewRecorder()
	s.Router().ServeHTTP(rec, req)
	if rec.Code != 403 {
		t.Errorf("from the network: want 403, got %d", rec.Code)
	}
}

// A pane without a secret is refused even with a request signed with the
// empty key, which anyone could make.
func TestInboxChannel_PaneWithoutSecretIsRefused(t *testing.T) {
	s, srv, paneID, _ := channelServer(t)
	pane, _ := s.Manager.PaneByID(paneID)
	pane.HookSecret = ""
	path := "/panes/" + paneID + "/inbox/read"
	req, _ := nethttp.NewRequest("POST", srv.URL+path, nil)
	sig, ts, nonce := signHookRequest(t, "", "POST", path, nil)
	req.Header.Set(HookAuthHeaderSig, sig)
	req.Header.Set(HookAuthHeaderTs, ts)
	req.Header.Set(HookAuthHeaderNonce, nonce)
	resp, err := nethttp.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 403 {
		t.Errorf("want 403, got %d", resp.StatusCode)
	}
}
