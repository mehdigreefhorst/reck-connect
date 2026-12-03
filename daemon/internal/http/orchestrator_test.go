package http

import (
	"context"
	"encoding/json"
	nethttp "net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"nhooyr.io/websocket"

	"github.com/rudie-verweij/reck-connect/daemon/internal/events"
	"github.com/rudie-verweij/reck-connect/daemon/internal/orchestrator"
	"github.com/rudie-verweij/reck-connect/daemon/internal/pty"
	"github.com/rudie-verweij/reck-connect/daemon/internal/sessions"
	"github.com/rudie-verweij/reck-connect/proto"
)

func withOrchestrator(t *testing.T, s *Server) {
	t.Helper()
	root, err := os.MkdirTemp("", "http-orch-root-*")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(root) })
	c, err := orchestrator.New(orchestrator.Config{Manager: s.Manager, Root: root, DaemonURL: "http://127.0.0.1:1", HookCommand: "/bin/true", Machine: s.machineID()})
	if err != nil {
		t.Fatal(err)
	}
	s.Orchestrator = c
	t.Cleanup(func() { _ = c.Reset() })
}

func TestOpenAndResetRoutes(t *testing.T) {
	s, _ := newServerWithReporting(t)
	bare := httptest.NewServer(newTestHandler(t, s))
	if code, _ := postJSONStatus(t, bare.URL+"/orchestrator/open", `{}`); code != 503 {
		t.Errorf("no controller: want 503, got %d", code)
	}
	bare.Close()

	withOrchestrator(t, s)
	srv := httptest.NewServer(newTestHandler(t, s))
	defer srv.Close()

	open := func(body string) proto.OrchestratorOpenResponse {
		t.Helper()
		code, raw := postJSONStatus(t, srv.URL+"/orchestrator/open", body)
		if code != 200 {
			t.Fatalf("open: %d %s", code, raw)
		}
		var out proto.OrchestratorOpenResponse
		if err := json.Unmarshal([]byte(raw), &out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	first := open(`{"cols":120,"rows":40}`)
	if first.ProjectID != orchestrator.ProjectID || first.PaneID == "" {
		t.Fatalf("open: %+v", first)
	}
	if again := open(``); again.PaneID != first.PaneID {
		t.Errorf("second open must return the same pane: %s vs %s", again.PaneID, first.PaneID)
	}
	// The satellite attaches through the ordinary project detail route.
	var detail proto.ProjectDetail
	getJSON(t, srv.URL+"/projects/"+orchestrator.ProjectID, &detail)
	if len(detail.Panes) != 1 || detail.Panes[0].ID != first.PaneID || detail.Panes[0].ReportBack {
		t.Errorf("hidden project detail: %+v", detail.Panes)
	}
	if code, _ := postJSONStatus(t, srv.URL+"/orchestrator/reset", ``); code != 200 {
		t.Errorf("reset: want 200, got %d", code)
	}
	if after := open(`{}`); after.PaneID == first.PaneID {
		t.Error("open after reset must start a new pane")
	}
	if code, _ := postJSONStatus(t, srv.URL+"/orchestrator/open", `{"cols":-1}`); code != 400 {
		t.Errorf("bad size: want 400, got %d", code)
	}
}

func TestHealth_ReportsMachine(t *testing.T) {
	s := newServer(t)
	srv := httptest.NewServer(newTestHandler(t, s))
	defer srv.Close()
	var h proto.HealthResponse
	getJSON(t, srv.URL+"/health", &h)
	if h.Machine != "station" {
		t.Errorf("default machine = %q, want station", h.Machine)
	}
	s.Machine = "local:ab12cd34"
	getJSON(t, srv.URL+"/health", &h)
	if h.Machine != "local:ab12cd34" {
		t.Errorf("machine = %q", h.Machine)
	}
}

func dialOrch(t *testing.T, srvURL, token string) (*websocket.Conn, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	opts := &websocket.DialOptions{}
	if token != "" {
		opts.Subprotocols = []string{"reck-bearer." + token}
	}
	c, _, err := websocket.Dial(ctx, strings.Replace(srvURL, "http", "ws", 1)+"/ws/orchestrator", opts)
	if err == nil {
		t.Cleanup(func() { _ = c.CloseNow() })
	}
	return c, err
}

func readView(t *testing.T, c *websocket.Conn) proto.OrchViewMessage {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, data, err := c.Read(ctx)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	var m proto.OrchViewMessage
	if err := json.Unmarshal(data, &m); err != nil {
		t.Fatal(err)
	}
	return m
}

func TestViewRoutes(t *testing.T) {
	s, _ := newServerWithReporting(t)
	withOrchestrator(t, s)
	// The real router, with real auth: the channel must not open without
	// the bearer subprotocol.
	srv := httptest.NewServer(s.Router())
	defer srv.Close()
	if _, err := dialOrch(t, srv.URL, ""); err == nil {
		t.Fatal("the channel opened without a token")
	}
	if _, err := dialOrch(t, srv.URL, "wrong-token"); err == nil {
		t.Fatal("the channel opened with a wrong token")
	}
	c, err := dialOrch(t, srv.URL, testDaemonToken)
	if err != nil {
		t.Fatalf("dial with the daemon token: %v", err)
	}
	first := readView(t, c)
	if first.Type != "view" || first.Machine != "station" || len(first.Placed) != 0 {
		t.Fatalf("first message: %+v", first)
	}
	s.Orchestrator.View().Place("station|p1|s:one")
	s.Orchestrator.View().Place("station|p1|s:two")
	readView(t, c)
	if got := readView(t, c); len(got.Placed) != 2 {
		t.Fatalf("after two placements: %+v", got)
	}

	authed := httptest.NewServer(newTestHandler(t, s))
	defer authed.Close()
	if code, _ := postJSONStatus(t, authed.URL+"/orchestrator/view/remove", `{"chat_id":"station|p1|s:one"}`); code != 200 {
		t.Fatalf("remove: %d", code)
	}
	if got := readView(t, c); len(got.Placed) != 1 || got.Placed[0] != "station|p1|s:two" {
		t.Fatalf("peers must get a view without the removed chat: %+v", got)
	}
	if code, _ := postJSONStatus(t, authed.URL+"/orchestrator/view/remove", `{}`); code != 400 {
		t.Errorf("missing chat_id: want 400, got %d", code)
	}
	// Opening the orchestrator reaches the channel too.
	if code, _ := postJSONStatus(t, authed.URL+"/orchestrator/open", `{}`); code != 200 {
		t.Fatalf("open: %d", code)
	}
	if got := readView(t, c); got.PaneID == "" {
		t.Fatalf("the view must name the new pane: %+v", got)
	}
}

func mcpPost(t *testing.T, base, token string) int {
	t.Helper()
	req, _ := nethttp.NewRequest("POST", base+"/orchestrator/mcp",
		strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/list","params":{}}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := nethttp.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	return resp.StatusCode
}

// The tools endpoint takes the orchestrator pane's own credential and
// nothing else: in particular not the daemon token, which that pane is
// never given.
func TestMCPRoute_OwnCredentialOnly(t *testing.T) {
	s, _ := newServerWithReporting(t)
	raw := httptest.NewServer(s.Router())
	defer raw.Close()
	if code := mcpPost(t, raw.URL, testDaemonToken); code != 503 {
		t.Errorf("no controller: want 503, got %d", code)
	}
	withOrchestrator(t, s)
	if code := mcpPost(t, raw.URL, ""); code != 401 {
		t.Errorf("no token: want 401, got %d", code)
	}
	if code := mcpPost(t, raw.URL, testDaemonToken); code != 401 {
		t.Errorf("daemon token: want 401, got %d", code)
	}
	if code := mcpPost(t, raw.URL, s.Orchestrator.Token()); code != 200 {
		t.Errorf("orchestrator token: want 200, got %d", code)
	}
	// The orchestrator token opens nothing else.
	req, _ := nethttp.NewRequest("GET", raw.URL+"/chats", nil)
	req.Header.Set("Authorization", "Bearer "+s.Orchestrator.Token())
	resp, err := nethttp.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 401 {
		t.Errorf("the orchestrator token must not work on other routes: got %d", resp.StatusCode)
	}
}

func TestChatsSendOpenResumeRoutes(t *testing.T) {
	s, pane := newServerWithReporting(t)
	srv := httptest.NewServer(newTestHandler(t, s))
	defer srv.Close()
	sid, _ := pane.CurrentSession()
	chatID := "station|p1|s:" + sid

	// Not ready yet: the agent has not reported session_start. Answer it
	// here so the test does not wait out the readiness timeout.
	if code := postAgentEvent(t, srv.URL, pane, "?kind=session_start&agent=claude-code", []byte(`{"project_id":"p1"}`)); code != 200 {
		t.Fatalf("session_start: %d", code)
	}
	takeSubmits(t, pane)
	code, body := postJSONStatus(t, srv.URL+"/chats/send", `{"chat_id":"`+chatID+`","text":"hello"}`)
	if code != 200 || !strings.Contains(body, `"queued":false`) {
		t.Fatalf("send: %d %s", code, body)
	}
	postAgentEvent(t, srv.URL, pane, "?kind=permission_request&agent=claude-code", []byte(`{"project_id":"p1"}`))
	if code, body = postJSONStatus(t, srv.URL+"/chats/send", `{"chat_id":"`+chatID+`","text":"yes"}`); code != 409 || !strings.Contains(body, "permission prompt") {
		t.Errorf("a chat waiting on the user: want 409 with the reason, got %d %s", code, body)
	}
	for body, want := range map[string]int{
		`{"chat_id":"station|p1|s:33333333-3333-4333-8333-333333333333","text":"x"}`: 404,
		`{"chat_id":"local:zz|p1|s:` + sid + `","text":"x"}`:                         400,
		`{"chat_id":"garbage","text":"x"}`:                                           400,
		`{"chat_id":"` + chatID + `","text":"  "}`:                                   400,
	} {
		if code, _ := postJSONStatus(t, srv.URL+"/chats/send", body); code != want {
			t.Errorf("send %s: want %d, got %d", body, want, code)
		}
	}

	code, body = postJSONStatus(t, srv.URL+"/chats/open", `{"project_id":"p1"}`)
	var opened proto.CreatePaneResponse
	if code != 200 || json.Unmarshal([]byte(body), &opened) != nil || opened.PaneID == "" || opened.PaneID == pane.ID {
		t.Fatalf("open: %d %s", code, body)
	}
	t.Cleanup(func() { _ = s.Manager.DeletePane("p1", opened.PaneID) })
	code, body = postJSONStatus(t, srv.URL+"/chats/open", `{"project_id":"p1","name":"fix-login\ntimeout"}`)
	var named proto.CreatePaneResponse
	if code != 200 || json.Unmarshal([]byte(body), &named) != nil {
		t.Fatalf("open with a name: %d %s", code, body)
	}
	t.Cleanup(func() { _ = s.Manager.DeletePane("p1", named.PaneID) })
	np, ok := s.Manager.PaneByID(named.PaneID)
	if !ok {
		t.Fatalf("no pane %s", named.PaneID)
	}
	if _, got := np.CurrentSession(); got != "fix-login timeout" {
		t.Errorf("a named chat is launched under its cleaned name: got %q", got)
	}
	if code, _ := postJSONStatus(t, srv.URL+"/chats/open", `{"project_id":"nope"}`); code != 404 {
		t.Errorf("open in an unknown project: want 404, got %d", code)
	}
	if code, _ := postJSONStatus(t, srv.URL+"/chats/open", `{"project_id":"__reck_orchestrator__"}`); code != 404 {
		t.Errorf("open in the hidden project: want 404, got %d", code)
	}
	if code, _ := postJSONStatus(t, srv.URL+"/chats/resume", `{"chat_id":"`+chatID+`"}`); code != 409 {
		t.Errorf("resuming an open chat: want 409, got %d", code)
	}
	if code, _ := postJSONStatus(t, srv.URL+"/chats/resume", `{"chat_id":"station|p1|s:33333333-3333-4333-8333-333333333333"}`); code != 404 {
		t.Errorf("resuming an unknown chat: want 404, got %d", code)
	}
}

// takeSubmits plays the agent's side of a submit: when typed text leaves
// the input box it reports the prompt, as Claude Code's UserPromptSubmit
// hook would. Without it a send is "not submitted".
func takeSubmits(t *testing.T, pane *pty.Pane) {
	t.Helper()
	stop := make(chan struct{})
	t.Cleanup(func() { close(stop) })
	go func() {
		wasTyped := false
		for {
			select {
			case <-stop:
				return
			case <-time.After(5 * time.Millisecond):
			}
			if _, typed := pane.UnsubmittedInputAt(); wasTyped && !typed {
				pane.RecordEvent(events.Event{Kind: events.KindUserPrompt, At: time.Now()})
				pane.RecordEvent(events.Event{Kind: events.KindStop, At: time.Now()})
				wasTyped = false
			} else {
				wasTyped = typed
			}
		}
	}()
}

// The orchestrator's chat has a real chat id (#222): it is listed, and a
// message sent to that id arrives in its pane. Its project stays hidden
// and its chats stay its controller's to open.
func TestOrchestratorChat_AddressableByID(t *testing.T) {
	s, _ := newServerWithReporting(t)
	withOrchestrator(t, s)
	srv := httptest.NewServer(newTestHandler(t, s))
	defer srv.Close()

	if code, raw := postJSONStatus(t, srv.URL+"/orchestrator/open", `{}`); code != 200 {
		t.Fatalf("open: %d %s", code, raw)
	}
	pane, ok := s.Orchestrator.Pane()
	if !ok {
		t.Fatal("no orchestrator pane")
	}
	sid, _ := pane.CurrentSession()
	chatID := s.machineID() + "|" + orchestrator.ProjectID + "|s:" + sid

	var list proto.ChatsListResponse
	getJSON(t, srv.URL+"/chats", &list)
	listed := false
	for _, c := range list.Chats {
		listed = listed || (c.ID == chatID && c.ProjectName == "Orchestrator")
	}
	if !listed {
		t.Fatalf("GET /chats must list the orchestrator's chat %s: %+v", chatID, list.Chats)
	}

	if code := postAgentEvent(t, srv.URL, pane, "?kind=session_start&agent=claude-code", []byte(`{"project_id":"`+orchestrator.ProjectID+`"}`)); code != 200 {
		t.Fatalf("session_start: %d", code)
	}
	takeSubmits(t, pane)
	code, body := postJSONStatus(t, srv.URL+"/chats/send", `{"chat_id":"`+chatID+`","text":"hello orchestrator"}`)
	if code != 200 || !strings.Contains(body, `"queued":false`) {
		t.Fatalf("a message to the orchestrator's chat id must arrive: %d %s", code, body)
	}
	if n := pane.EventsSeen(); n == 0 {
		t.Error("the orchestrator's pane never took the message")
	}

	// Closed, it is still listed and readable, but only its controller
	// resumes it.
	if err := s.Manager.DeletePane(orchestrator.ProjectID, pane.ID); err != nil {
		t.Fatal(err)
	}
	pane.WaitForExit(3 * time.Second)
	home := t.TempDir() // a closed chat is listed when its transcript exists
	t.Setenv("HOME", home)
	tdir := filepath.Join(home, ".claude", "projects", sessions.EncodeCwd(home))
	if err := os.MkdirAll(tdir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(tdir, sid+".jsonl"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := s.Manager.Sessions().Upsert(orchestrator.ProjectID, sessions.Entry{Kind: proto.PaneKindClaude, SessionID: sid, Cwd: home, LastActiveAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	getJSON(t, srv.URL+"/chats?state=closed", &list)
	closed := false
	for _, c := range list.Chats {
		closed = closed || (c.ID == chatID && c.State == proto.ChatStateClosed)
	}
	if !closed {
		t.Errorf("the closed orchestrator chat must still be listed: %+v", list.Chats)
	}
	if code, body := postJSONStatus(t, srv.URL+"/chats/resume", `{"chat_id":"`+chatID+`"}`); code != 403 {
		t.Errorf("chats/resume of the orchestrator's chat must refuse with 403: %d %s", code, body)
	}
	if code, _ := postJSONStatus(t, srv.URL+"/chats/open", `{"project_id":"`+orchestrator.ProjectID+`"}`); code != 404 {
		t.Errorf("chats/open in the orchestrator's project must still refuse: %d", code)
	}
	var projects proto.ProjectsListResponse
	getJSON(t, srv.URL+"/projects", &projects)
	for _, p := range projects.Projects {
		if p.ID == orchestrator.ProjectID {
			t.Errorf("the orchestrator's project must stay off the projects list: %+v", p)
		}
	}
}
