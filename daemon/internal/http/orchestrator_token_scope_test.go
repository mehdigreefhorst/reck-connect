package http

import (
	nethttp "net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// An orchestrator's own token cannot change any orchestrator, its own
// included: every route that manages them takes the daemon token only.
func TestOrchestratorToken_CannotManageOrchestrators(t *testing.T) {
	s, _ := newServerWithReporting(t)
	withOrchestrator(t, s)
	info, err := s.Orchestrator.Create("Ops")
	if err != nil {
		t.Fatal(err)
	}
	raw := httptest.NewServer(s.Router())
	defer raw.Close()

	routes := []struct{ method, path, body string }{
		{"PUT", "/orchestrator/" + info.ID + "/permissions", `{}`},
		{"PUT", "/orchestrator/main/permissions", `{}`},
		{"GET", "/orchestrator/" + info.ID + "/permissions", ""},
		{"POST", "/orchestrator/" + info.ID + "/close", ""},
		{"POST", "/orchestrator/" + info.ID + "/reopen", ""},
		{"DELETE", "/orchestrator/" + info.ID, ""},
		{"PATCH", "/orchestrator/" + info.ID, `{"name":"Mine"}`},
		{"POST", "/orchestrator/create", `{"name":"More"}`},
		{"GET", "/orchestrator/settings", ""},
		{"PUT", "/orchestrator/settings", `{"use_pane_defaults":true}`},
		{"POST", "/orchestrator/restart", ""},
	}
	for _, tok := range []string{s.Orchestrator.TokenFor(info.ID), s.Orchestrator.Token()} {
		for _, r := range routes {
			req, _ := nethttp.NewRequest(r.method, raw.URL+r.path, strings.NewReader(r.body))
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Authorization", "Bearer "+tok)
			resp, err := nethttp.DefaultClient.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			resp.Body.Close()
			if resp.StatusCode != nethttp.StatusUnauthorized {
				t.Errorf("%s %s with an orchestrator token: want 401, got %d", r.method, r.path, resp.StatusCode)
			}
		}
	}
	// Nothing changed.
	if l := s.Orchestrator.List(); len(l) != 2 || l[1].Name != "Ops" || l[1].Closed {
		t.Fatalf("list = %+v", l)
	}
	if p, _ := s.Orchestrator.PermissionsOf(info.ID); !p.Actions.Send {
		t.Fatal("permissions must be untouched")
	}
}
