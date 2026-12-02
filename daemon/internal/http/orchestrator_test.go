package http

import (
	"encoding/json"
	"net/http/httptest"
	"os"
	"testing"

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
	c, err := orchestrator.New(orchestrator.Config{Manager: s.Manager, Root: root, DaemonURL: "http://127.0.0.1:1", HookCommand: "/bin/true"})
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
