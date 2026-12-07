package http

import (
	"context"
	"encoding/json"
	"io"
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
	"github.com/rudie-verweij/reck-connect/daemon/internal/summaries"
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
	if len(detail.Panes) != 1 || detail.Panes[0].ID != first.PaneID {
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
	// The stand-in agent shows it took the text, as Claude Code's
	// UserPromptSubmit hook would; without it the send is "not submitted".
	stop := make(chan struct{})
	defer close(stop)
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

func putJSONStatus(t *testing.T, url, body string) (int, string) {
	t.Helper()
	req, err := nethttp.NewRequest(nethttp.MethodPut, url, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := nethttp.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b)
}

func TestSettingsRoute_RoundTrip(t *testing.T) {
	s, _ := newServerWithReporting(t)
	withOrchestrator(t, s)
	srv := httptest.NewServer(newTestHandler(t, s))
	defer srv.Close()

	var got proto.OrchestratorSettings
	getJSON(t, srv.URL+"/orchestrator/settings", &got)
	if !got.UsePaneDefaults || got.Prompt != "" || got.DefaultPrompt != orchestrator.DefaultPrompt() {
		t.Fatalf("defaults: %+v", got)
	}
	if got.NotesPath != filepath.Join(s.Orchestrator.Folder(), "CLAUDE.md") {
		t.Errorf("notes path = %q", got.NotesPath)
	}

	code, raw := putJSONStatus(t, srv.URL+"/orchestrator/settings", `{"use_pane_defaults":false,"extra_args":["--chrome"],"prompt":"be brief"}`)
	if code != 200 {
		t.Fatalf("put: %d %s", code, raw)
	}
	getJSON(t, srv.URL+"/orchestrator/settings", &got)
	if got.UsePaneDefaults || len(got.ExtraArgs) != 1 || got.ExtraArgs[0] != "--chrome" || got.Prompt != "be brief" {
		t.Fatalf("after put: %+v", got)
	}

	long, _ := json.Marshal(proto.OrchestratorSettingsUpdate{UsePaneDefaults: true, Prompt: strings.Repeat("a", 20_001)})
	if code, _ := putJSONStatus(t, srv.URL+"/orchestrator/settings", string(long)); code != 400 {
		t.Errorf("a prompt over 20,000 characters: want 400, got %d", code)
	}
	if code, _ := putJSONStatus(t, srv.URL+"/orchestrator/settings", `{"use_pane_defaults":false,"extra_args":["--add-dir","/etc"]}`); code != 400 {
		t.Errorf("refused flags: want 400, got %d", code)
	}
	for _, bad := range []string{`["--settings","{\"permissions\":{\"deny\":[\"mcp__reck\"]}}"]`, `["--disallowedTools","mcp__reck"]`, `["-p"]`, `["--mcp-config","x.json"]`} {
		if code, _ := putJSONStatus(t, srv.URL+"/orchestrator/settings", `{"use_pane_defaults":false,"extra_args":`+bad+`}`); code != 400 {
			t.Errorf("%s: want 400, got %d", bad, code)
		}
	}
	if code, _ := putJSONStatus(t, srv.URL+"/orchestrator/settings", `nope`); code != 400 {
		t.Errorf("bad json: want 400, got %d", code)
	}
	getJSON(t, srv.URL+"/orchestrator/settings", &got)
	if got.Prompt != "be brief" {
		t.Errorf("a rejected put must change nothing: %+v", got)
	}
}

func TestSettingsRoute_SummariesGroup(t *testing.T) {
	s, _ := newServerWithReporting(t)
	withOrchestrator(t, s)
	path := filepath.Join(t.TempDir(), "summaries-settings.json")
	s.SummarySettings = summaries.NewSettingsStore(path)
	srv := httptest.NewServer(newTestHandler(t, s))
	defer srv.Close()

	var got proto.OrchestratorSettings
	getJSON(t, srv.URL+"/orchestrator/settings", &got)
	def := summaries.DefaultSettings()
	if got.Summaries == nil || got.Summaries.MaxForks != def.MaxForks || got.Summaries.SummaryWords != 150 || !got.Summaries.Enabled {
		t.Fatalf("summaries defaults: %+v", got.Summaries)
	}
	if r := got.SummariesRanges["max_forks"]; r.Min != 1 || r.Max != 8 {
		t.Fatalf("ranges: %+v", got.SummariesRanges)
	}

	// Launch settings alone leave the summaries group as it is.
	if code, raw := putJSONStatus(t, srv.URL+"/orchestrator/settings", `{"use_pane_defaults":true}`); code != 200 {
		t.Fatalf("put without summaries: %d %s", code, raw)
	}
	want := *got.Summaries
	want.Enabled = false
	want.ReportQuietSeconds = 120
	want.RealFileEdit = false
	body, _ := json.Marshal(proto.OrchestratorSettingsUpdate{UsePaneDefaults: true, Summaries: &want})
	if code, raw := putJSONStatus(t, srv.URL+"/orchestrator/settings", string(body)); code != 200 {
		t.Fatalf("put: %d %s", code, raw)
	}
	if st := s.SummarySettings.Get(); st.Enabled || st.ReportQuietSeconds != 120 || st.RealFileEdit {
		t.Fatalf("store after put: %+v", st)
	}
	getJSON(t, srv.URL+"/orchestrator/settings", &got)
	if *got.Summaries != want {
		t.Fatalf("after put: %+v", got.Summaries)
	}

	// Out of range: 400, and neither group changes.
	bad := want
	bad.MaxForks = 50
	body, _ = json.Marshal(proto.OrchestratorSettingsUpdate{UsePaneDefaults: false, ExtraArgs: []string{"--chrome"}, Summaries: &bad})
	if code, _ := putJSONStatus(t, srv.URL+"/orchestrator/settings", string(body)); code != 400 {
		t.Fatalf("out of range: want 400, got %d", code)
	}
	getJSON(t, srv.URL+"/orchestrator/settings", &got)
	if *got.Summaries != want || !got.UsePaneDefaults {
		t.Fatalf("a rejected put must change nothing: %+v", got)
	}
}

// When the summaries file cannot be written, the launch settings written
// just before are put back: a PUT changes both groups or neither.
func TestSettingsRoute_AllOrNothing(t *testing.T) {
	s, _ := newServerWithReporting(t)
	withOrchestrator(t, s)
	ro := filepath.Join(t.TempDir(), "ro")
	if err := os.MkdirAll(ro, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(ro, 0o700) })
	s.SummarySettings = summaries.NewSettingsStore(filepath.Join(ro, "summaries-settings.json"))
	srv := httptest.NewServer(newTestHandler(t, s))
	defer srv.Close()

	sum := summaries.DefaultSettings()
	sum.MaxForks = 3
	wire := proto.SummariesSettings(sum)
	body, _ := json.Marshal(proto.OrchestratorSettingsUpdate{UsePaneDefaults: false, ExtraArgs: []string{"--chrome"}, Prompt: "new", Summaries: &wire})
	if code, _ := putJSONStatus(t, srv.URL+"/orchestrator/settings", string(body)); code != 500 {
		t.Fatalf("unwritable summaries file: want 500, got %d", code)
	}
	var got proto.OrchestratorSettings
	getJSON(t, srv.URL+"/orchestrator/settings", &got)
	if !got.UsePaneDefaults || got.Prompt != "" || len(got.ExtraArgs) != 0 || got.Summaries.MaxForks != 2 {
		t.Fatalf("a failed PUT changed settings: %+v", got)
	}
}

func TestOpenRoute_AcceptsExtraArgsAndRestartKeepsSession(t *testing.T) {
	s, _ := newServerWithReporting(t)
	withOrchestrator(t, s)
	srv := httptest.NewServer(newTestHandler(t, s))
	defer srv.Close()
	code, raw := postJSONStatus(t, srv.URL+"/orchestrator/open", `{"cols":80,"rows":24,"extra_args":["--remote-control"]}`)
	if code != 200 {
		t.Fatalf("open with extras: %d %s", code, raw)
	}
	if code, _ := postJSONStatus(t, srv.URL+"/orchestrator/open", `{"extra_args":"--x"}`); code != 400 {
		t.Errorf("extra_args must be a list: want 400, got %d", code)
	}
	if code, raw := postJSONStatus(t, srv.URL+"/orchestrator/restart", ``); code != 200 {
		t.Fatalf("restart: %d %s", code, raw)
	}
	if _, ok := s.Orchestrator.Pane(); ok {
		t.Error("restart must close the pane")
	}
}

func TestOpenRoute_BackoffIs503AndSettingsShowTheFailure(t *testing.T) {
	s, _ := newServerWithReporting(t)
	withOrchestrator(t, s)
	s.Orchestrator.SetStartTiming(2*time.Second, time.Hour)
	srv := httptest.NewServer(newTestHandler(t, s))
	defer srv.Close()
	// Two starts that die at once put the orchestrator in back-off.
	for i := 0; i < 2; i++ {
		code, raw := postJSONStatus(t, srv.URL+"/orchestrator/open", `{}`)
		if code != 200 {
			t.Fatalf("open %d: %d %s", i, code, raw)
		}
		p, ok := s.Orchestrator.Pane()
		if !ok {
			t.Fatal("no pane")
		}
		p.Kill()
		p.WaitForExit(2 * time.Second)
		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) && s.Orchestrator.LastStartError() == "" {
			time.Sleep(10 * time.Millisecond)
		}
		time.Sleep(200 * time.Millisecond)
	}
	if code, raw := postJSONStatus(t, srv.URL+"/orchestrator/open", `{}`); code != 503 {
		t.Errorf("open in back-off: want 503, got %d %s", code, raw)
	}
	var got proto.OrchestratorSettings
	getJSON(t, srv.URL+"/orchestrator/settings", &got)
	if got.LastStartError == "" {
		t.Error("settings must carry the start failure")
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

func TestSettingsRoute_ChatStart(t *testing.T) {
	s, _ := newServerWithReporting(t)
	withOrchestrator(t, s)
	srv := httptest.NewServer(newTestHandler(t, s))
	defer srv.Close()
	url := srv.URL + "/orchestrator/settings"

	var got proto.OrchestratorSettings
	getJSON(t, url, &got)
	if got.ChatStart == nil || got.ChatStart.Default.Model != "opus" || got.ChatStart.Default.RemoteControl != "on" {
		t.Fatalf("default: %+v", got.ChatStart)
	}
	if code, raw := putJSONStatus(t, url, `{"use_pane_defaults":true,"chat_start":{"default":{"model":"sonnet"},"projects":{"web":{"effort":"high"}}}}`); code != 200 {
		t.Fatalf("put: %d %s", code, raw)
	}
	// An older app sends no chat_start: the configuration stays.
	if code, raw := putJSONStatus(t, url, `{"use_pane_defaults":true,"prompt":"be brief"}`); code != 200 {
		t.Fatalf("older put: %d %s", code, raw)
	}
	getJSON(t, url, &got)
	if got.ChatStart == nil || got.ChatStart.Default.Model != "sonnet" || got.ChatStart.Projects["web"].Effort != "high" || got.Prompt != "be brief" {
		t.Fatalf("after puts: %+v", got.ChatStart)
	}
	for _, bad := range []string{`{"default":{"model":"a b"}}`, `{"default":{},"projects":{"web":{"remote_control":"yes"}}}`, `{"default":{"effort":"huge"}}`} {
		if code, _ := putJSONStatus(t, url, `{"use_pane_defaults":true,"chat_start":`+bad+`}`); code != 400 {
			t.Errorf("%s: want 400, got %d", bad, code)
		}
	}
}

func TestOrchestratorPanelAndStripRoutes_WithoutTheDatabase(t *testing.T) {
	s, _ := newServerWithReporting(t)
	withOrchestrator(t, s)
	srv := httptest.NewServer(newTestHandler(t, s))
	defer srv.Close()
	req, _ := nethttp.NewRequest("PUT", srv.URL+"/orchestrator/panel", strings.NewReader(`{"chat_ids":["station|p1|s:a"]}`))
	resp, err := nethttp.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 503 {
		t.Fatalf("panel without reck.db: want 503, got %d", resp.StatusCode)
	}
	for path, want := range map[string]int{
		"/orchestrator/artifacts":                        503,
		"/orchestrator/artifacts?orchestrator=o-0000000": 400,
	} {
		resp, err := nethttp.Get(srv.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != want {
			t.Errorf("GET %s: want %d, got %d", path, want, resp.StatusCode)
		}
	}
}
