package http

import (
	"net/http/httptest"
	"testing"

	"github.com/rudie-verweij/reck-connect/proto"
)

// #283 round 2: hide and show an orchestrator's tab.
func TestOrchestratorHideRoutes(t *testing.T) {
	s, _ := newServerWithReporting(t)
	withOrchestrator(t, s)
	srv := httptest.NewServer(newTestHandler(t, s))
	defer srv.Close()
	var made proto.OrchestratorInfo
	if code := doJSON(t, "POST", srv.URL+"/orchestrator/create", `{"name":"Session"}`, &made); code != 200 {
		t.Fatalf("create: %d", code)
	}
	var list proto.OrchestratorList
	if code := doJSON(t, "POST", srv.URL+"/orchestrator/main/hide", "", &list); code != 200 {
		t.Fatalf("hide main: %d", code)
	}
	if !list.Orchestrators[0].Hidden {
		t.Fatalf("main must be hidden: %+v", list.Orchestrators[0])
	}
	if code := doJSON(t, "POST", srv.URL+"/orchestrator/"+made.ID+"/hide", "", nil); code != 400 {
		t.Fatalf("hiding the last visible one: want 400, got %d", code)
	}
	var shown proto.OrchestratorList
	if code := doJSON(t, "POST", srv.URL+"/orchestrator/main/show", "", &shown); code != 200 || shown.Orchestrators[0].Hidden {
		t.Fatalf("show main: %d %+v", code, shown.Orchestrators[0])
	}
	if code := doJSON(t, "POST", srv.URL+"/orchestrator/o-nobody/hide", "", nil); code != 404 {
		t.Fatalf("unknown: want 404, got %d", code)
	}
}
