package http

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	nethttp "net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/rudie-verweij/reck-connect/daemon/internal/chats"
	"github.com/rudie-verweij/reck-connect/daemon/internal/inbox"
	"github.com/rudie-verweij/reck-connect/daemon/internal/pty"
	"github.com/rudie-verweij/reck-connect/daemon/internal/summaries"
	"github.com/rudie-verweij/reck-connect/proto"
)

// postRequest posts a tell_orchestrator request, signed over its body
// with secret ("" unsigned).
func postRequest(t *testing.T, srv *httptest.Server, paneID, secret string, body []byte) (int, proto.InboxRequestResponse) {
	t.Helper()
	path := "/panes/" + paneID + "/inbox/request"
	req, _ := nethttp.NewRequest("POST", srv.URL+path, bytes.NewReader(body))
	if secret != "" {
		sig, ts, nonce := signHookRequest(t, secret, "POST", path, body)
		req.Header.Set(HookAuthHeaderSig, sig)
		req.Header.Set(HookAuthHeaderTs, ts)
		req.Header.Set(HookAuthHeaderNonce, nonce)
	}
	resp, err := nethttp.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	var got proto.InboxRequestResponse
	_ = json.Unmarshal(raw, &got)
	return resp.StatusCode, got
}

func requestBody(text string) []byte {
	b, _ := json.Marshal(proto.InboxRequestRequest{Text: text})
	return b
}

func TestInboxRequest_GoesToTheOrchestratorHere(t *testing.T) {
	s, srv, paneID, chatID := channelServer(t)
	pane, _ := s.Manager.PaneByID(paneID)
	var got []proto.ChatReport
	s.TellOrchestrator = func(rep proto.ChatReport) (string, error) {
		got = append(got, rep)
		return "delivered to Orchestrator", nil
	}
	code, resp := postRequest(t, srv, paneID, pane.HookSecret, requestBody("Please merge #12\nit is green"))
	if code != 200 || !resp.Delivered || resp.Result != "delivered to Orchestrator" {
		t.Fatalf("request: %d %+v", code, resp)
	}
	if len(got) != 1 {
		t.Fatalf("one request reaches the orchestrator: %v", got)
	}
	rep := got[0]
	if rep.Outcome != "request" || rep.Summary != "Please merge #12\nit is green" || rep.ChatID != chatID ||
		rep.OrchestratorMachine != "station" || rep.Orchestrator != "" || rep.Project == "" || rep.ChatName == "" {
		t.Fatalf("the request is a report from this chat, for the first orchestrator here: %+v", rep)
	}
	if n := len(s.Reports.After(0)); n != 0 {
		t.Errorf("a request for an orchestrator here is not also in the report log: %d", n)
	}
}

func TestInboxRequest_TheLastOrchestratorAndItsAnswer(t *testing.T) {
	s, srv, paneID, _ := channelServer(t)
	pane, _ := s.Manager.PaneByID(paneID)
	pane.MarkOrchestratorTurn(time.Now(), pty.Sender{ID: "o2", Machine: "station"})
	var to string
	s.TellOrchestrator = func(rep proto.ChatReport) (string, error) {
		to = rep.Orchestrator
		return "", errors.New("the orchestrator is not running")
	}
	code, resp := postRequest(t, srv, paneID, pane.HookSecret, requestBody("help"))
	if code != 200 || resp.Delivered || resp.Result != "the orchestrator is not running" || to != "o2" {
		t.Fatalf("the chat hears why it was not delivered: %d %+v to=%q", code, resp, to)
	}
}

func TestInboxRequest_ForAnotherMachineGoesThroughTheReportLog(t *testing.T) {
	s, srv, paneID, _ := channelServer(t)
	pane, _ := s.Manager.PaneByID(paneID)
	pane.MarkOrchestratorTurn(time.Now(), pty.Sender{ID: "main", Machine: "mac"})
	s.TellOrchestrator = func(proto.ChatReport) (string, error) {
		t.Fatal("not for an orchestrator here")
		return "", nil
	}
	code, resp := postRequest(t, srv, paneID, pane.HookSecret, requestBody("help"))
	if code != 200 || !resp.Delivered || !strings.Contains(resp.Result, "mac") {
		t.Fatalf("sent over the bridge: %d %+v", code, resp)
	}
	reps := s.Reports.After(0)
	if len(reps) != 1 || reps[0].Outcome != "request" || reps[0].OrchestratorMachine != "mac" || reps[0].Orchestrator != "main" {
		t.Fatalf("in the report log for mac: %+v", reps)
	}
}

func TestInboxRequest_Refusals(t *testing.T) {
	s, srv, paneID, _ := channelServer(t)
	pane, _ := s.Manager.PaneByID(paneID)
	s.TellOrchestrator = func(proto.ChatReport) (string, error) { return "ok", nil }
	body := requestBody("help")

	if code, _ := postRequest(t, srv, paneID, "", body); code != 401 {
		t.Errorf("unsigned: want 401, got %d", code)
	}
	// Signed without the body: the body is not covered, so it is refused.
	path := "/panes/" + paneID + "/inbox/request"
	req, _ := nethttp.NewRequest("POST", srv.URL+path, bytes.NewReader(body))
	sig, ts, nonce := signHookRequest(t, pane.HookSecret, "POST", path, nil)
	req.Header.Set(HookAuthHeaderSig, sig)
	req.Header.Set(HookAuthHeaderTs, ts)
	req.Header.Set(HookAuthHeaderNonce, nonce)
	if resp, err := nethttp.DefaultClient.Do(req); err != nil || resp.StatusCode != 401 {
		t.Errorf("a signature without the body: want 401, got %v %v", resp.StatusCode, err)
	}
	if code, _ := postRequest(t, srv, paneID, pane.HookSecret, requestBody("   ")); code != 400 {
		t.Errorf("empty text: want 400, got %d", code)
	}
	if code, _ := postRequest(t, srv, paneID, pane.HookSecret, requestBody(strings.Repeat("é", MaxRequestRunes+1))); code != 400 {
		t.Errorf("too long: want 400, got %d", code)
	}
	if code, _ := postRequest(t, srv, paneID, pane.HookSecret, []byte(`{"text":"`+strings.Repeat("x", 17<<10)+`"}`)); code != 413 {
		t.Errorf("a body over 16 KiB: want 413, got %d", code)
	}
	s.TellOrchestrator = nil
	if code, resp := postRequest(t, srv, paneID, pane.HookSecret, body); code != 200 || resp.Delivered {
		t.Errorf("no orchestrator on this daemon: not delivered, got %d %+v", code, resp)
	}
}

func TestInboxRequest_RateLimit(t *testing.T) {
	s, srv, paneID, _ := channelServer(t)
	pane, _ := s.Manager.PaneByID(paneID)
	s.TellOrchestrator = func(proto.ChatReport) (string, error) { return "ok", nil }
	for i := 0; i < requestsPerChat; i++ {
		if code, _ := postRequest(t, srv, paneID, pane.HookSecret, requestBody("help")); code != 200 {
			t.Fatalf("request %d: %d", i, code)
		}
	}
	if code, _ := postRequest(t, srv, paneID, pane.HookSecret, requestBody("help")); code != 429 {
		t.Fatalf("over the chat's limit: want 429, got %d", code)
	}
}

func TestRequestLimiter_PerOrchestratorAndWindow(t *testing.T) {
	now := time.Unix(1000, 0)
	l := newRequestLimiter(func() time.Time { return now })
	for i := 0; i < requestsPerOrchestrator; i++ {
		chat := string(rune('a'+i%26)) + string(rune('a'+i/26))
		if !l.allow(chat, "station/main") {
			t.Fatalf("request %d refused", i)
		}
	}
	if l.allow("zz", "station/main") {
		t.Fatal("over the orchestrator's limit")
	}
	if !l.allow("zz", "station/o2") {
		t.Fatal("another orchestrator has its own limit")
	}
	now = now.Add(time.Minute + time.Second)
	if !l.allow("zz", "station/main") {
		t.Fatal("a minute later the window is free again")
	}
}

func TestWireMessage_LabelsARequest(t *testing.T) {
	s, _, _, chatID := channelServer(t)
	_, _ = s.Inbox.PostInternal(inbox.Personal(chatID), inbox.Message{From: "web / fix", Title: "request: merge", Status: "request"})
	got := wireMessage(s.Inbox.Pending(chatID)[0])
	if got.Inbox != "request" {
		t.Fatalf("a request reads as one: %+v", got)
	}
}

// 2000 characters that JSON escapes (< is <, 6 bytes) still fit.
func TestInboxRequest_FullLengthEscapedTextFits(t *testing.T) {
	s, srv, paneID, _ := channelServer(t)
	pane, _ := s.Manager.PaneByID(paneID)
	s.TellOrchestrator = func(proto.ChatReport) (string, error) { return "ok", nil }
	for _, text := range []string{strings.Repeat("<", MaxRequestRunes), strings.Repeat("😀", MaxRequestRunes)} {
		if code, _ := postRequest(t, srv, paneID, pane.HookSecret, requestBody(text)); code != 200 {
			t.Fatalf("a full-length request is accepted: %d", code)
		}
	}
}

// #341: a delivered request is noted with the summaries scheduler, so it
// stands as the turn's summary; an undelivered one is not.
func TestInboxRequest_ADeliveredRequestIsTheChatsSummary(t *testing.T) {
	s, srv, paneID, _ := channelServer(t)
	pane, _ := s.Manager.PaneByID(paneID)
	store := summaries.NewStore(t.TempDir())
	s.Summaries = &summaries.Scheduler{Store: store}
	fail := true
	s.TellOrchestrator = func(proto.ChatReport) (string, error) {
		if fail {
			return "", errors.New("the orchestrator is not running")
		}
		return "delivered", nil
	}
	v, ok := chats.SummaryViewFor(s.Manager, s.Machine, pane)
	if !ok || v.SessionID == "" {
		t.Fatalf("test pane needs a session: %+v", v)
	}
	postRequest(t, srv, paneID, pane.HookSecret, requestBody("not delivered"))
	if _, ok := store.Latest(v.ProjectID, v.SessionID); ok {
		t.Fatal("an undelivered request is no summary")
	}
	fail = false
	postRequest(t, srv, paneID, pane.HookSecret, requestBody("Filed #341"))
	latest, ok := store.Latest(v.ProjectID, v.SessionID)
	if !ok || latest.Text != "Filed #341" || latest.Trigger != "request" {
		t.Fatalf("latest = %+v %v", latest, ok)
	}
}

// #363: an orchestrator's note reads as a note.
func TestWireMessage_LabelsANote(t *testing.T) {
	s, _, _, chatID := channelServer(t)
	_, _ = s.Inbox.PostNote(chatID, "Orchestrator", "fyi")
	got := wireMessage(s.Inbox.Pending(chatID)[0])
	if got.Inbox != "note" {
		t.Fatalf("a note reads as one: %+v", got)
	}
}
