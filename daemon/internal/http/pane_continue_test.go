package http

import (
	"encoding/json"
	"io"
	"log/slog"
	nethttp "net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/rudie-verweij/reck-connect/daemon/internal/chats"
	"github.com/rudie-verweij/reck-connect/daemon/internal/config"
	"github.com/rudie-verweij/reck-connect/daemon/internal/events"
	"github.com/rudie-verweij/reck-connect/daemon/internal/pty"
	"github.com/rudie-verweij/reck-connect/daemon/internal/sessions"
	"github.com/rudie-verweij/reck-connect/daemon/internal/ws"
	"github.com/rudie-verweij/reck-connect/proto"
)

// newServerWithResumedMidTurnChat runs a chat (a fake agent that echoes
// its input), makes it mid-turn, stops the daemon (no holders: the chat
// ends) and starts a new one, which resumes the chat into a new pane. It
// returns the new daemon's server and the resumed pane.
func newServerWithResumedMidTurnChat(t *testing.T) (*Server, *pty.Pane) {
	t.Helper()
	ensureTestDaemonToken(t)
	// Not t.TempDir: exit bookkeeping and the scrollback flush may still
	// write here while the test ends.
	dir, err := os.MkdirTemp("", "http-continue-*")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	t.Setenv("HOME", dir)
	configPath := filepath.Join(dir, "projects.toml")
	if err := os.WriteFile(configPath, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	store, err := sessions.NewStore(filepath.Join(dir, "sessions"))
	if err != nil {
		t.Fatal(err)
	}
	newManager := func() *pty.Manager {
		return pty.NewManagerFromConfig(pty.ManagerConfig{
			Projects:      []config.Project{{ID: "p1", Name: "P1", Cwd: dir, DefaultPane: "shell", Shell: []string{"/bin/sh"}, Available: true}},
			ClaudeCmd:     []string{"/bin/sh", "-c", "exec cat", "claude"},
			ConfigPath:    configPath,
			Sessions:      store,
			ScrollbackDir: filepath.Join(dir, ".reck", "scrollback"),
		})
	}
	before := newManager()
	old, err := before.CreatePane("p1", proto.PaneKindClaude, 80, 24)
	if err != nil {
		t.Fatal(err)
	}
	sid, _ := old.CurrentSession()
	tdir := filepath.Join(dir, ".claude", "projects", sessions.EncodeCwd(dir))
	if err := os.MkdirAll(tdir, 0o700); err != nil {
		t.Fatal(err)
	}
	line, _ := json.Marshal(map[string]any{"type": "user", "message": map[string]any{"role": "user", "content": "hi"}})
	if err := os.WriteFile(filepath.Join(tdir, sid+".jsonl"), append(line, '\n'), 0o600); err != nil {
		t.Fatal(err)
	}
	old.RecordEvent(events.Event{Kind: events.KindUserPrompt, At: time.Now()})
	before.ShutdownPanes()
	if !old.WaitForExit(5 * time.Second) {
		t.Fatal("old pane did not exit")
	}

	mgr := newManager()
	mgr.RestoreOrphans(80, 24)
	var pane *pty.Pane
	for _, p := range mgr.PanesInProject("p1") {
		if id, _ := p.CurrentSession(); id == sid {
			pane = p
		}
	}
	if pane == nil {
		t.Fatal("the chat was not resumed")
	}
	t.Cleanup(func() {
		_ = mgr.DeletePane("p1", pane.ID)
		pane.WaitForExit(2 * time.Second)
	})
	if !pane.ContinueOffered() {
		t.Fatal("the resumed pane should offer Continue")
	}
	s := &Server{Manager: mgr, WS: &ws.Handler{Manager: mgr, Logger: slog.New(slog.NewTextHandler(io.Discard, nil))},
		StartedAt: time.Now(), Version: "test"}
	return s, pane
}

func continueReq(t *testing.T, method, url string) *nethttp.Response {
	t.Helper()
	req, _ := nethttp.NewRequest(method, url, nil)
	r, err := nethttp.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestPaneContinue_sendsThePromptOnceOnClick(t *testing.T) {
	s, pane := newServerWithResumedMidTurnChat(t)
	srv := httptest.NewServer(newTestHandler(t, s))
	defer srv.Close()
	url := srv.URL + "/projects/p1/panes/" + pane.ID + "/continue"

	// Offered on the wire; nothing typed into the chat yet.
	detail, ok := s.Manager.ProjectDetail("p1")
	if !ok {
		t.Fatal("no project")
	}
	var offered bool
	for _, p := range detail.Panes {
		if p.ID == pane.ID {
			offered = p.ContinueOffered
		}
	}
	if !offered {
		t.Fatal("project detail should carry continue_offered")
	}
	time.Sleep(200 * time.Millisecond)
	if strings.Contains(string(pane.ReplayTail(64<<10)), "Continue where you left off") {
		t.Fatal("the prompt was typed before the click")
	}

	// The fake agent's hooks: it reports its start (after a wake, if the
	// pane came back asleep), and a prompt once the text reaches it.
	go func() {
		deadline := time.Now().Add(10 * time.Second)
		for time.Now().Before(deadline) {
			if pane.State() == proto.PaneStateRunning && !pane.ReadyForInput() && pane.IsStarted() {
				pane.RecordEvent(events.Event{Kind: events.KindSessionStart, At: time.Now()})
			}
			if strings.Contains(string(pane.ReplayTail(64<<10)), "Continue where you left off") {
				// After the Enter that follows the paste.
				time.Sleep(chats.SubmitGap + 200*time.Millisecond)
				pane.RecordEvent(events.Event{Kind: events.KindUserPrompt, At: time.Now()})
				return
			}
			time.Sleep(20 * time.Millisecond)
		}
	}()
	r := continueReq(t, nethttp.MethodPost, url)
	body, _ := io.ReadAll(r.Body)
	r.Body.Close()
	if r.StatusCode != nethttp.StatusOK {
		t.Fatalf("continue = %d %s", r.StatusCode, body)
	}
	if pane.ContinueOffered() {
		t.Fatal("the offer should be gone after the click")
	}
	// The fake agent (cat) prints each pasted line once, raw; the tty's
	// own echo shows the escape as ^[.
	if got := strings.Count(string(pane.ReplayTail(64<<10)), "\x1b[200~"+pty.ContinuePrompt); got != 1 {
		t.Fatalf("prompt pasted %d times, want 1", got)
	}
	// A second click has nothing to answer.
	r = continueReq(t, nethttp.MethodPost, url)
	r.Body.Close()
	if r.StatusCode != nethttp.StatusConflict {
		t.Fatalf("second continue = %d, want 409", r.StatusCode)
	}
}

func TestPaneContinue_dismissSendsNothing(t *testing.T) {
	s, pane := newServerWithResumedMidTurnChat(t)
	srv := httptest.NewServer(newTestHandler(t, s))
	defer srv.Close()
	r := continueReq(t, nethttp.MethodDelete, srv.URL+"/projects/p1/panes/"+pane.ID+"/continue")
	r.Body.Close()
	if r.StatusCode != nethttp.StatusNoContent {
		t.Fatalf("dismiss = %d", r.StatusCode)
	}
	if pane.ContinueOffered() {
		t.Fatal("dismiss should drop the offer")
	}
	time.Sleep(200 * time.Millisecond)
	if strings.Contains(string(pane.ReplayTail(64<<10)), "Continue where you left off") {
		t.Fatal("dismiss typed the prompt")
	}
	r = continueReq(t, nethttp.MethodDelete, srv.URL+"/projects/p1/panes/p_nope/continue")
	r.Body.Close()
	if r.StatusCode != nethttp.StatusNotFound {
		t.Fatalf("dismiss unknown pane = %d, want 404", r.StatusCode)
	}
	r = continueReq(t, nethttp.MethodPost, srv.URL+"/projects/p1/panes/p_nope/continue")
	r.Body.Close()
	if r.StatusCode != nethttp.StatusNotFound {
		t.Fatalf("continue unknown pane = %d, want 404", r.StatusCode)
	}
}
