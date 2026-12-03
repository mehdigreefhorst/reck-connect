package http

import (
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	nethttp "net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/rudie-verweij/reck-connect/daemon/internal/chats"
	"github.com/rudie-verweij/reck-connect/daemon/internal/config"
	"github.com/rudie-verweij/reck-connect/daemon/internal/pty"
	"github.com/rudie-verweij/reck-connect/daemon/internal/sessions"
	"github.com/rudie-verweij/reck-connect/daemon/internal/ws"
	"github.com/rudie-verweij/reck-connect/proto"
)

func TestChatsRoute_ListsAndFilters(t *testing.T) {
	s := newServer(t)
	srv := httptest.NewServer(newTestHandler(t, s))
	defer srv.Close()

	var got proto.ChatsListResponse
	getJSON(t, srv.URL+"/chats", &got)
	if got.Chats == nil || len(got.Chats) != 0 {
		t.Fatalf("want an empty, non-null list for a project with no chats, got %#v", got.Chats)
	}

	resp := mustGet(t, srv.URL+"/chats?state=bogus")
	if resp.StatusCode != nethttp.StatusBadRequest {
		t.Errorf("bad state: want 400, got %d", resp.StatusCode)
	}
	resp.Body.Close()

	resp = mustGet(t, srv.URL+"/chats?state=running,closed&awake=1&project_id=p1")
	if resp.StatusCode != nethttp.StatusOK {
		t.Errorf("valid filters: want 200, got %d", resp.StatusCode)
	}
	if err := json.NewDecoder(resp.Body).Decode(&got); err != nil {
		t.Errorf("decode: %v", err)
	}
	resp.Body.Close()

	raw := httptest.NewServer(s.Router()) // no bearer-injecting wrapper
	defer raw.Close()
	bare := mustGet(t, raw.URL+"/chats")
	if bare.StatusCode != nethttp.StatusUnauthorized {
		t.Errorf("no bearer: want 401, got %d", bare.StatusCode)
	}
	bare.Body.Close()
}

func mustGet(t *testing.T, url string) *nethttp.Response {
	t.Helper()
	resp, err := nethttp.Get(url)
	if err != nil {
		t.Fatal(err)
	}
	return resp
}

const chatFixtureSID = "22222222-2222-4222-8222-222222222222"

// newServerWithClosedChat is newServer plus a session store holding one
// closed Claude session in p1 whose transcript is the chats fixture.
func newServerWithClosedChat(t *testing.T) (*Server, string) {
	t.Helper()
	ensureTestDaemonToken(t)
	dir := t.TempDir()
	t.Setenv("HOME", dir) // transcripts are looked up under ~/.claude/projects
	configPath := filepath.Join(dir, "projects.toml")
	if err := os.WriteFile(configPath, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	storeDir, err := os.MkdirTemp("", "http-chats-sessions-*")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(storeDir) })
	store, err := sessions.NewStore(storeDir)
	if err != nil {
		t.Fatal(err)
	}
	fx, err := os.ReadFile(filepath.Join("..", "chats", "testdata", "session.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	tdir := filepath.Join(dir, ".claude", "projects", sessions.EncodeCwd(dir))
	if err := os.MkdirAll(tdir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(tdir, chatFixtureSID+".jsonl"), fx, 0o600); err != nil {
		t.Fatal(err)
	}
	when := time.Now().Add(-time.Hour)
	if err := store.Upsert("p1", sessions.Entry{SessionID: chatFixtureSID, Name: "escape fix", Cwd: dir,
		Kind: proto.PaneKindClaude, CreatedAt: when, LastActiveAt: when}); err != nil {
		t.Fatal(err)
	}
	mgr := pty.NewManager(
		[]config.Project{{ID: "p1", Name: "P1", Cwd: dir, DefaultPane: "shell", Shell: []string{"/bin/sh"}, Available: true}},
		[]string{"/bin/echo", "placeholder"}, configPath, store)
	s := &Server{Manager: mgr, WS: &ws.Handler{Manager: mgr, Logger: slog.New(slog.NewTextHandler(io.Discard, nil))},
		StartedAt: time.Now(), Version: "test"}
	return s, "station|p1|s:" + chatFixtureSID
}

func TestChatsRead(t *testing.T) {
	s, chatID := newServerWithClosedChat(t)
	srv := httptest.NewServer(newTestHandler(t, s))
	defer srv.Close()

	var got proto.ChatReadResponse
	getJSON(t, srv.URL+"/chats/read?messages=2&chat="+url.QueryEscape(chatID), &got)
	if got.Chat.ID != chatID || got.Chat.State != proto.ChatStateClosed {
		t.Errorf("chat: %+v", got.Chat)
	}
	if len(got.Messages) != 2 || got.Messages[1].Text != "The Escape fix is merged and live.\nAll 795 tests pass." {
		t.Errorf("messages: %+v", got.Messages)
	}
	if got.Terminal != "" {
		t.Errorf("a closed chat has no terminal output, got %q", got.Terminal)
	}

	getJSON(t, srv.URL+"/chats/read?chat="+url.QueryEscape(chatID), &got)
	if len(got.Messages) != 4 {
		t.Errorf("default is the last 20 messages; fixture has 4, got %d", len(got.Messages))
	}

	for query, want := range map[string]int{
		"chat=" + url.QueryEscape("station|p1|s:33333333-3333-4333-8333-333333333333"): nethttp.StatusNotFound,
		"chat=" + url.QueryEscape("local:abc|p1|s:"+chatFixtureSID):                    nethttp.StatusBadRequest,
		"chat=garbage": nethttp.StatusBadRequest,
		"":             nethttp.StatusBadRequest,
		"messages=abc&chat=" + url.QueryEscape(chatID): nethttp.StatusBadRequest,
	} {
		resp := mustGet(t, srv.URL+"/chats/read?"+query)
		if resp.StatusCode != want {
			t.Errorf("read?%s: want %d, got %d", query, want, resp.StatusCode)
		}
		resp.Body.Close()
	}
}

func TestChatsSearch(t *testing.T) {
	s, chatID := newServerWithClosedChat(t)
	srv := httptest.NewServer(newTestHandler(t, s))
	defer srv.Close()

	var got proto.ChatSearchResponse
	getJSON(t, srv.URL+"/chats/search?q=dialog+component", &got)
	if len(got.Hits) != 1 || got.Hits[0].Chat.ID != chatID || got.Hits[0].Snippet == "" {
		t.Fatalf("content search: %+v", got)
	}
	getJSON(t, srv.URL+"/chats/search?q=no-such-text-anywhere", &got)
	if got.Hits == nil || len(got.Hits) != 0 {
		t.Errorf("no match must be an empty, non-null list: %#v", got.Hits)
	}
	for _, q := range []string{"", "q=", "q=x&limit=abc"} {
		resp := mustGet(t, srv.URL+"/chats/search?"+q)
		if resp.StatusCode != nethttp.StatusBadRequest {
			t.Errorf("search?%s: want 400, got %d", q, resp.StatusCode)
		}
		resp.Body.Close()
	}
}

// newServerWithReporting is newServerWithClosedChat with a real agent
// command, report-back on by default and the event reporter wired exactly
// as main.go wires it. It returns a Claude pane whose transcript ends with
// a 500-character assistant message.
func newServerWithReporting(t *testing.T) (*Server, *pty.Pane) {
	t.Helper()
	ensureTestDaemonToken(t)
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	configPath := filepath.Join(dir, "projects.toml")
	if err := os.WriteFile(configPath, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	storeDir, err := os.MkdirTemp("", "http-reports-sessions-*")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(storeDir) })
	store, err := sessions.NewStore(storeDir)
	if err != nil {
		t.Fatal(err)
	}
	mgr := pty.NewManagerFromConfig(pty.ManagerConfig{
		Projects: []config.Project{{ID: "p1", Name: "P1", Cwd: dir, DefaultPane: "shell", Shell: []string{"/bin/sh"}, Available: true}},
		// A stand-in agent that stays alive whatever flags it is given.
		ClaudeCmd:         []string{"/bin/sh", "-c", "sleep 600", "claude"},
		ConfigPath:        configPath,
		Sessions:          store,
		ReportBackDefault: true,
	})
	s := &Server{Manager: mgr, WS: &ws.Handler{Manager: mgr, Logger: slog.New(slog.NewTextHandler(io.Discard, nil))},
		StartedAt: time.Now(), Version: "test", Reports: chats.NewReportLog()}
	mgr.OnPaneEvent(chats.NewEventReporter(mgr, s.Reports, s.chatLister()))

	pane, err := mgr.CreatePane("p1", proto.PaneKindClaude, 80, 24)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = mgr.DeletePane("p1", pane.ID) })
	sid, _ := pane.CurrentSession()
	tdir := filepath.Join(dir, ".claude", "projects", sessions.EncodeCwd(dir))
	if err := os.MkdirAll(tdir, 0o700); err != nil {
		t.Fatal(err)
	}
	line, _ := json.Marshal(map[string]any{"type": "assistant", "message": map[string]any{
		"role": "assistant", "content": []map[string]string{{"type": "text", "text": strings.Repeat("x", 500)}}}})
	if err := os.WriteFile(filepath.Join(tdir, sid+".jsonl"), append(line, '\n'), 0o600); err != nil {
		t.Fatal(err)
	}
	return s, pane
}

func getReports(t *testing.T, base string, after int) proto.ChatReportsResponse {
	t.Helper()
	var out proto.ChatReportsResponse
	getJSON(t, fmt.Sprintf("%s/chats/reports?after=%d", base, after), &out)
	return out
}

func TestAgentEvent_ProducesReport(t *testing.T) {
	s, pane := newServerWithReporting(t)
	srv := httptest.NewServer(newTestHandler(t, s))
	defer srv.Close()
	body := []byte(`{"project_id":"p1"}`)

	if code := postAgentEvent(t, srv.URL, pane, "?kind=pre_tool&agent=claude-code", body); code != 200 {
		t.Fatalf("pre_tool: %d", code)
	}
	first := getReports(t, srv.URL, 0)
	if first.Epoch == "" || first.Reports == nil || len(first.Reports) != 0 {
		t.Fatalf("pre_tool must not report; want epoch and empty list, got %+v", first)
	}

	if code := postAgentEvent(t, srv.URL, pane, "?kind=stop&agent=claude-code", body); code != 200 {
		t.Fatalf("stop: %d", code)
	}
	got := getReports(t, srv.URL, 0)
	if len(got.Reports) != 1 {
		t.Fatalf("want one report after stop, got %+v", got.Reports)
	}
	sid, _ := pane.CurrentSession()
	r := got.Reports[0]
	if r.Outcome != "finished" || r.Project != "P1" || r.ChatID != "station|p1|s:"+sid || r.Seq != 1 || r.At == "" {
		t.Errorf("report: %+v", r)
	}
	if n := len([]rune(r.Last)); n != 300 {
		t.Errorf("Last must be cut to 300 characters, got %d", n)
	}
	if after := getReports(t, srv.URL, 1); len(after.Reports) != 0 || after.Epoch != got.Epoch {
		t.Errorf("after=1 must be empty with the same epoch: %+v", after)
	}

	if err := s.Manager.SetPaneReportBack(pane.ID, false); err != nil {
		t.Fatal(err)
	}
	postAgentEvent(t, srv.URL, pane, "?kind=stop&agent=claude-code", body)
	if got := getReports(t, srv.URL, 0); len(got.Reports) != 1 {
		t.Errorf("report-back off: no new report, got %d", len(got.Reports))
	}

	resp := mustGet(t, srv.URL+"/chats/reports?after=abc")
	if resp.StatusCode != nethttp.StatusBadRequest {
		t.Errorf("bad after: want 400, got %d", resp.StatusCode)
	}
	resp.Body.Close()
}

func postJSONStatus(t *testing.T, url, body string) (int, string) {
	t.Helper()
	resp, err := nethttp.Post(url, "application/json", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b)
}

func TestReportBackEndpoint(t *testing.T) {
	s, pane := newServerWithReporting(t)
	srv := httptest.NewServer(newTestHandler(t, s))
	defer srv.Close()

	code, body := postJSONStatus(t, srv.URL+"/panes/"+pane.ID+"/report-back", `{"report_back":false}`)
	if code != 200 || !strings.Contains(body, `"report_back":false`) {
		t.Fatalf("want 200 echo, got %d %s", code, body)
	}
	var detail proto.ProjectDetail
	getJSON(t, srv.URL+"/projects/p1", &detail)
	found := false
	for _, p := range detail.Panes {
		if p.ID == pane.ID {
			found = true
			if p.ReportBack {
				t.Error("project detail must show report_back false")
			}
		}
	}
	if !found {
		t.Fatal("claude pane missing from project detail")
	}
	shell, err := s.Manager.CreatePane("p1", proto.PaneKindShell, 80, 24)
	if err != nil {
		t.Fatal(err)
	}
	if code, _ := postJSONStatus(t, srv.URL+"/panes/"+shell.ID+"/report-back", `{"report_back":true}`); code != 400 {
		t.Errorf("shell pane: want 400, got %d", code)
	}
	if code, _ := postJSONStatus(t, srv.URL+"/panes/nope/report-back", `{"report_back":true}`); code != 404 {
		t.Errorf("unknown pane: want 404, got %d", code)
	}
	if code, _ := postJSONStatus(t, srv.URL+"/panes/"+pane.ID+"/report-back", `not json`); code != 400 {
		t.Errorf("bad body: want 400, got %d", code)
	}
}

// #220: a message typed but not taken is a 409 carrying the explanation,
// so a peer's Send passes on "do not send it again".
func TestWriteChatError_NotSubmittedIsConflict(t *testing.T) {
	rec := httptest.NewRecorder()
	writeChatError(rec, chats.ErrNotSubmitted)
	if rec.Code != nethttp.StatusConflict {
		t.Fatalf("status = %d, want 409", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "Do not send it again") {
		t.Fatalf("body = %q", rec.Body.String())
	}
}

func TestWriteChatError_BusyAndDraftAreConflicts(t *testing.T) {
	for _, err := range []error{chats.ErrChatBusy, chats.ErrChatHasDraft} {
		rec := httptest.NewRecorder()
		writeChatError(rec, err)
		if rec.Code != nethttp.StatusConflict {
			t.Errorf("%v: status = %d, want 409", err, rec.Code)
		}
	}
}
