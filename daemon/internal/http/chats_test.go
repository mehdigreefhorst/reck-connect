package http

import (
	"encoding/json"
	"io"
	"log/slog"
	nethttp "net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"testing"
	"time"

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
