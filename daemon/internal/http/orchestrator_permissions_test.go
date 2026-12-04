package http

import (
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/rudie-verweij/reck-connect/daemon/internal/orchestrator"
	"github.com/rudie-verweij/reck-connect/proto"
)

func TestOrchestratorPermissionsRoutes(t *testing.T) {
	s, _ := newServerWithReporting(t)
	withOrchestrator(t, s)
	srv := httptest.NewServer(newTestHandler(t, s))
	defer srv.Close()
	var made proto.OrchestratorInfo
	if code := doJSON(t, "POST", srv.URL+"/orchestrator/create", `{"name":"Ops"}`, &made); code != 200 {
		t.Fatalf("create: %d", code)
	}
	url := srv.URL + "/orchestrator/" + made.ID + "/permissions"

	var got proto.OrchestratorPermissions
	if code := doJSON(t, "GET", url, "", &got); code != 200 {
		t.Fatalf("get: %d", code)
	}
	if got.Projects.Mode != "all" || !got.Actions.Send || !got.Reports || got.Launch.RemoteControl != "inherit" || got.Projects.List == nil {
		t.Fatalf("defaults = %+v", got)
	}

	body := `{"projects":{"mode":"list","list":[{"machine":"station","project_id":"p1"},{"machine":"mac","project_id":"notes"}]},
		"actions":{"read":true,"send":false,"open":true,"close":false,"place":true},"reports":false,
		"launch":{"model":"opus","effort":"high","remote_control":"off"},"extra_instructions":"Web only.","inbox":false}`
	var put proto.OrchestratorPermissions
	if code := doJSON(t, "PUT", url, body, &put); code != 200 {
		t.Fatalf("put: %d", code)
	}
	if put.Actions.Send || put.Reports || len(put.Projects.List) != 2 || put.Launch.Model != "opus" {
		t.Fatalf("put answer = %+v", put)
	}
	stored, err := s.Orchestrator.PermissionsOf(made.ID)
	if err != nil || stored.Actions.Send || stored.ExtraInstructions != "Web only." {
		t.Fatalf("stored = %+v %v", stored, err)
	}
	// A partial body keeps the defaults for what it leaves out.
	if code := doJSON(t, "PUT", url, `{"actions":{"send":false}}`, &put); code != 200 || !put.Actions.Read || put.Actions.Send || put.Projects.Mode != "all" {
		t.Fatalf("partial put: %d %+v", code, put)
	}

	bad := map[string]string{
		"mode":           `{"projects":{"mode":"some"}}`,
		"machine":        `{"projects":{"mode":"list","list":[{"machine":"pc","project_id":"p1"}]}}`,
		"project id":     `{"projects":{"mode":"list","list":[{"machine":"station","project_id":"../x"}]}}`,
		"effort":         `{"launch":{"effort":"turbo"}}`,
		"model flag":     `{"launch":{"model":"--print"}}`,
		"remote":         `{"launch":{"remote_control":"yes"}}`,
		"instructions":   `{"extra_instructions":"` + strings.Repeat("a", orchestrator.MaxExtraInstructionsChars+1) + `"}`,
		"unknown field":  `{"actions":{"sudo":true}}`,
		"not json":       `{`,
		"wrong type":     `{"reports":"yes"}`,
		"control chars":  `{"extra_instructions":"a\u001bb"}`,
		"too many":       `{"projects":{"mode":"list","list":[` + strings.Repeat(`{"machine":"station","project_id":"p1"},`, orchestrator.MaxPermissionProjects) + `{"machine":"station","project_id":"p2"}]}}`,
		"hidden project": `{"projects":{"mode":"list","list":[{"machine":"station","project_id":"__reck_orchestrator__"}]}}`,
	}
	for name, b := range bad {
		if code := doJSON(t, "PUT", url, b, nil); code != 400 {
			t.Errorf("%s: want 400, got %d", name, code)
		}
	}
	for _, id := range []string{"o-00000000", "nope"} {
		if code := doJSON(t, "GET", srv.URL+"/orchestrator/"+id+"/permissions", "", nil); code != 404 {
			t.Errorf("get %s: want 404, got %d", id, code)
		}
		if code := doJSON(t, "PUT", srv.URL+"/orchestrator/"+id+"/permissions", `{}`, nil); code != 404 {
			t.Errorf("put %s: want 404, got %d", id, code)
		}
	}
	if code := doJSON(t, "GET", srv.URL+"/orchestrator/main/permissions", "", &got); code != 200 || !got.Actions.Send {
		t.Fatalf("the first's permissions: %d %+v", code, got)
	}
}

func TestOrchestratorCloseReopenRoutes(t *testing.T) {
	s, _ := newServerWithReporting(t)
	withOrchestrator(t, s)
	srv := httptest.NewServer(newTestHandler(t, s))
	defer srv.Close()
	var made proto.OrchestratorInfo
	doJSON(t, "POST", srv.URL+"/orchestrator/create", `{"name":"Ops"}`, &made)

	for _, path := range []string{"/orchestrator/main/close"} {
		if code := doJSON(t, "POST", srv.URL+path, "", nil); code != 400 {
			t.Errorf("%s: the first cannot be closed: %d", path, code)
		}
	}
	if code := doJSON(t, "DELETE", srv.URL+"/orchestrator/main", "", nil); code != 400 {
		t.Errorf("the first cannot be deleted: %d", code)
	}
	var list proto.OrchestratorList
	if code := doJSON(t, "POST", srv.URL+"/orchestrator/"+made.ID+"/close", "", &list); code != 200 {
		t.Fatalf("close: %d", code)
	}
	if len(list.Orchestrators) != 2 || !list.Orchestrators[1].Closed {
		t.Fatalf("closed stays listed: %+v", list)
	}
	if code := doJSON(t, "POST", srv.URL+"/orchestrator/open", `{"orchestrator":"`+made.ID+`"}`, nil); code != 409 {
		t.Errorf("open a closed one: want 409, got %d", code)
	}
	var reopened proto.OrchestratorList
	if code := doJSON(t, "POST", srv.URL+"/orchestrator/"+made.ID+"/reopen", "", &reopened); code != 200 || reopened.Orchestrators[1].Closed {
		t.Fatalf("reopen: %d %+v", code, reopened)
	}
	var opened proto.OrchestratorOpenResponse
	if code := doJSON(t, "POST", srv.URL+"/orchestrator/open", `{"orchestrator":"`+made.ID+`"}`, &opened); code != 200 || opened.PaneID == "" {
		t.Fatalf("open after reopen: %d %+v", code, opened)
	}
	if code := doJSON(t, "POST", srv.URL+"/orchestrator/o-00000000/close", "", nil); code != 404 {
		t.Errorf("close unknown: %d", code)
	}
}
