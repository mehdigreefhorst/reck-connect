package http

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"nhooyr.io/websocket"

	"github.com/rudie-verweij/reck-connect/daemon/internal/orchestrator"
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
	var list proto.ChatsListResponse
	getJSON(t, srv.URL+"/chats", &list)
	for _, c := range list.Chats {
		if c.ProjectID == orchestrator.ProjectID {
			t.Errorf("the orchestrator must not list itself as a chat: %+v", c)
		}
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
