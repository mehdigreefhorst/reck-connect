package http

import (
	"net/http/httptest"
	"testing"

	"github.com/rudie-verweij/reck-connect/proto"
)

func TestOrchestratorFrontRoutes(t *testing.T) {
	s, _ := newServerWithReporting(t)
	withOrchestrator(t, s)
	srv := httptest.NewServer(newTestHandler(t, s))
	defer srv.Close()
	if code := doJSON(t, "GET", srv.URL+"/orchestrator/front", "", nil); code != 204 {
		t.Fatalf("before any switch: want 204, got %d", code)
	}
	if code := doJSON(t, "POST", srv.URL+"/orchestrator/main/front", "", nil); code != 204 {
		t.Fatalf("set: %d", code)
	}
	var f proto.OrchestratorFront
	if code := doJSON(t, "GET", srv.URL+"/orchestrator/front", "", &f); code != 200 || f.ID != "main" || !f.IsMain || f.Since == "" {
		t.Fatalf("front: %d %+v", code, f)
	}
	if code := doJSON(t, "POST", srv.URL+"/orchestrator/o-nobody/front", "", nil); code != 404 {
		t.Fatalf("unknown: want 404, got %d", code)
	}
}
