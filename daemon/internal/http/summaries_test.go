package http

import (
	"context"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	nethttp "net/http"
	"net/url"

	"github.com/rudie-verweij/reck-connect/daemon/internal/sessions"
	"github.com/rudie-verweij/reck-connect/daemon/internal/summaries"
	"github.com/rudie-verweij/reck-connect/proto"
)

func TestSummariesRoute_ListAndPaginate(t *testing.T) {
	s, chatID := newServerWithClosedChat(t)
	store := summaries.NewStore(filepath.Join(t.TempDir(), "summaries"))
	s.Summaries = &summaries.Scheduler{Store: store}
	base := time.Date(2026, 12, 3, 9, 0, 0, 0, time.UTC)
	for i := 0; i < 5; i++ {
		if err := store.Append("p1", chatFixtureSID, summaries.Entry{At: base.Add(time.Duration(i) * time.Minute),
			Trigger: "settle", Kind: "summary", Text: "summary " + string(rune('A'+i))}); err != nil {
			t.Fatal(err)
		}
	}
	srv := httptest.NewServer(newTestHandler(t, s))
	defer srv.Close()

	var page proto.ChatSummariesResponse
	getJSON(t, srv.URL+"/chats/summaries?chat="+chatID+"&limit=2", &page)
	if len(page.Summaries) != 2 || page.Summaries[0].Text != "summary E" || page.Summaries[1].Text != "summary D" || page.Writing {
		t.Fatalf("page 1 = %+v", page)
	}
	var page2 proto.ChatSummariesResponse
	getJSON(t, srv.URL+"/chats/summaries?chat="+chatID+"&limit=2&before="+page.Summaries[1].At, &page2)
	if len(page2.Summaries) != 2 || page2.Summaries[0].Text != "summary C" {
		t.Fatalf("page 2 = %+v", page2)
	}
	var all proto.ChatSummariesResponse
	getJSON(t, srv.URL+"/chats/summaries?chat="+chatID, &all)
	if len(all.Summaries) != 5 {
		t.Fatalf("default limit: %d", len(all.Summaries))
	}

	// The chat list and read carry them too.
	var list proto.ChatsListResponse
	getJSON(t, srv.URL+"/chats", &list)
	if len(list.Chats) != 1 || list.Chats[0].LatestSummary == nil || list.Chats[0].LatestSummary.Text != "summary E" {
		t.Fatalf("chat list = %+v", list.Chats)
	}
	var read proto.ChatReadResponse
	getJSON(t, srv.URL+"/chats/read?chat="+chatID, &read)
	if len(read.Summaries) != 3 || read.Summaries[0].Text != "summary E" {
		t.Fatalf("read summaries = %+v", read.Summaries)
	}

	for _, q := range []string{"", "chat=" + chatID + "&limit=0", "chat=" + chatID + "&limit=x", "chat=" + chatID + "&before=yesterday"} {
		resp := mustGet(t, srv.URL+"/chats/summaries?"+q)
		if resp.StatusCode != nethttp.StatusBadRequest {
			t.Errorf("summaries?%s: want 400, got %d", q, resp.StatusCode)
		}
		resp.Body.Close()
	}
	resp := mustGet(t, srv.URL+"/chats/summaries?chat=station|p1|s:nope")
	if resp.StatusCode != nethttp.StatusNotFound {
		t.Errorf("unknown chat: want 404, got %d", resp.StatusCode)
	}
	resp.Body.Close()
	if code, _ := postJSONStatus(t, srv.URL+"/chats/summaries/now", `{"chat_id":"`+chatID+`"}`); code != nethttp.StatusConflict {
		t.Errorf("summarise a closed chat: want 409, got %d", code)
	}
}

type blockingRunner struct {
	mu      sync.Mutex
	started chan struct{}
	release chan struct{}
}

func (r *blockingRunner) Run(ctx context.Context, req summaries.ForkRequest) (summaries.ForkResult, error) {
	r.mu.Lock()
	select {
	case <-r.started:
	default:
		close(r.started)
	}
	r.mu.Unlock()
	<-r.release
	return summaries.ForkResult{Text: "fresh summary"}, nil
}

func TestSummariesRoute_NowConflictWhileWriting(t *testing.T) {
	s, pane := newServerWithReporting(t)
	runner := &blockingRunner{started: make(chan struct{}), release: make(chan struct{})}
	s.Summaries.Forker = runner
	srv := httptest.NewServer(newTestHandler(t, s))
	defer srv.Close()
	sid, _ := pane.CurrentSession()
	chatID := "station|p1|s:" + sid

	code, body := postJSONStatus(t, srv.URL+"/chats/summaries/now", `{"chat_id":"`+chatID+`"}`)
	if code != 200 || !strings.Contains(body, `"started":true`) {
		t.Fatalf("now: %d %s", code, body)
	}
	<-runner.started
	var got proto.ChatSummariesResponse
	getJSON(t, srv.URL+"/chats/summaries?chat="+chatID, &got)
	if !got.Writing || got.Summaries == nil {
		t.Fatalf("while writing: %+v", got)
	}
	if code, _ := postJSONStatus(t, srv.URL+"/chats/summaries/now", `{"chat_id":"`+chatID+`"}`); code != nethttp.StatusConflict {
		t.Fatalf("second now while writing: want 409, got %d", code)
	}
	close(runner.release)
	s.Summaries.Wait()
	getJSON(t, srv.URL+"/chats/summaries?chat="+chatID, &got)
	if got.Writing || len(got.Summaries) != 1 || got.Summaries[0].Text != "fresh summary" || got.Summaries[0].Trigger != "now" {
		t.Fatalf("after: %+v", got)
	}

	shell, err := s.Manager.CreatePane("p1", proto.PaneKindShell, 80, 24)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Manager.DeletePane("p1", shell.ID) })
	// A shell is not a chat at all.
	if code, _ := postJSONStatus(t, srv.URL+"/chats/summaries/now", `{"chat_id":"station|p1|p:`+shell.ID+`"}`); code != nethttp.StatusNotFound {
		t.Errorf("shell pane: want 404, got %d", code)
	}
	if code, _ := postJSONStatus(t, srv.URL+"/chats/summaries/now", `not json`); code != nethttp.StatusBadRequest {
		t.Errorf("bad body: want 400, got %d", code)
	}
}

// Summaries written within one second page without skipping any.
func TestSummariesRoute_PagesWithinOneSecond(t *testing.T) {
	s, chatID := newServerWithClosedChat(t)
	store := summaries.NewStore(filepath.Join(t.TempDir(), "summaries"))
	s.Summaries = &summaries.Scheduler{Store: store}
	base := time.Date(2026, 12, 3, 9, 0, 0, 0, time.UTC)
	for i := 0; i < 3; i++ {
		if err := store.Append("p1", chatFixtureSID, summaries.Entry{At: base.Add(time.Duration(i) * 100 * time.Millisecond),
			Trigger: "settle", Kind: "summary", Text: "s" + string(rune('A'+i))}); err != nil {
			t.Fatal(err)
		}
	}
	srv := httptest.NewServer(newTestHandler(t, s))
	defer srv.Close()
	var seen []string
	before := ""
	for i := 0; i < 4; i++ {
		var page proto.ChatSummariesResponse
		u := srv.URL + "/chats/summaries?chat=" + chatID + "&limit=1"
		if before != "" {
			u += "&before=" + url.QueryEscape(before)
		}
		getJSON(t, u, &page)
		if len(page.Summaries) == 0 {
			break
		}
		seen = append(seen, page.Summaries[0].Text)
		before = page.Summaries[0].At
	}
	if strings.Join(seen, ",") != "sC,sB,sA" {
		t.Fatalf("paged %v, want sC,sB,sA", seen)
	}
}

// The app names the chat by its session or pane (no chat list needed).
func TestSummariesRoute_BySessionAndPane(t *testing.T) {
	s, pane := newServerWithReporting(t)
	sid, _ := pane.CurrentSession()
	if err := s.Summaries.Store.Append("p1", sid, summaries.Entry{At: time.Now(), Trigger: "settle", Kind: "summary", Text: "S1"}); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(newTestHandler(t, s))
	defer srv.Close()
	for _, q := range []string{"session=" + sid, "pane=" + pane.ID} {
		var page proto.ChatSummariesResponse
		getJSON(t, srv.URL+"/chats/summaries?"+q+"&limit=1", &page)
		if len(page.Summaries) != 1 || page.Summaries[0].Text != "S1" {
			t.Fatalf("%s: %+v", q, page)
		}
	}
	for _, q := range []string{"session=nope", "pane=p_nope"} {
		resp := mustGet(t, srv.URL+"/chats/summaries?"+q)
		if resp.StatusCode != nethttp.StatusNotFound {
			t.Errorf("%s: want 404, got %d", q, resp.StatusCode)
		}
		resp.Body.Close()
	}
	for _, body := range []string{`{"session_id":"` + sid + `"}`, `{"pane_id":"` + pane.ID + `"}`} {
		code, _ := postJSONStatus(t, srv.URL+"/chats/summaries/now", body)
		// No forker in this fixture: the chat is found and the fork is
		// started (stored as an excerpt), or one is already running.
		if code != nethttp.StatusOK && code != nethttp.StatusConflict {
			t.Errorf("now %s: got %d", body, code)
		}
	}
	if code, _ := postJSONStatus(t, srv.URL+"/chats/summaries/now", `{"session_id":"nope"}`); code != nethttp.StatusNotFound {
		t.Errorf("now unknown session: got %d", code)
	}
}

// The orchestrator's chat (hidden project) is found by its session or
// pane, and is still not in the chat list.
func TestSummariesRoute_OrchestratorChat(t *testing.T) {
	s, _ := newServerWithReporting(t)
	const orch = "__reck_orchestrator__"
	odir := t.TempDir()
	if err := s.Manager.EnsureHiddenProject(orch, "Orchestrator", odir, ""); err != nil {
		t.Fatal(err)
	}
	pane, err := s.Manager.CreatePane(orch, proto.PaneKindClaude, 80, 24)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Manager.DeletePane(orch, pane.ID) })
	sid, _ := pane.CurrentSession()
	home, _ := os.UserHomeDir()
	tdir := filepath.Join(home, ".claude", "projects", sessions.EncodeCwd(odir))
	_ = os.MkdirAll(tdir, 0o700)
	if err := os.WriteFile(filepath.Join(tdir, sid+".jsonl"), []byte(`{"type":"assistant","message":{"content":[{"type":"text","text":"hi"}]}}`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := s.Summaries.Store.Append(orch, sid, summaries.Entry{At: time.Now(), Trigger: "settle", Kind: "summary", Text: "O1"}); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(newTestHandler(t, s))
	defer srv.Close()
	for _, q := range []string{"session=" + sid, "pane=" + pane.ID} {
		var page proto.ChatSummariesResponse
		getJSON(t, srv.URL+"/chats/summaries?"+q, &page)
		if len(page.Summaries) != 1 || page.Summaries[0].Text != "O1" {
			t.Fatalf("%s: %+v", q, page)
		}
	}
	code, body := postJSONStatus(t, srv.URL+"/chats/summaries/now", `{"pane_id":"`+pane.ID+`"}`)
	if code == nethttp.StatusNotFound || code == nethttp.StatusBadRequest {
		t.Fatalf("summarise the orchestrator now: %d %s", code, body)
	}
	var list proto.ChatsListResponse
	getJSON(t, srv.URL+"/chats", &list)
	listed := false
	for _, c := range list.Chats {
		listed = listed || (c.ProjectID == orch && c.SessionID == sid)
	}
	if !listed {
		t.Fatal("the orchestrator's chat is addressable, so it is listed (#222)")
	}
}
