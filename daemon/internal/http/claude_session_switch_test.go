package http

import (
	"net/http/httptest"
	"testing"

	"github.com/rudie-verweij/reck-connect/daemon/internal/sessions"
	"github.com/rudie-verweij/reck-connect/proto"
)

// Issue #196: a Claude SessionStart hook with source resume/clear means the
// pane's process switched session; the daemon must follow it. "startup" must
// not rebind — a nested `claude` run from the pane's shell inherits the hook
// env and reports its own id that way.
func TestAgentEvent_claudeSessionStartFollowsInPaneSwitch(t *testing.T) {
	s, _, store := newServerWithCodexPane(t)
	srv := httptest.NewServer(newTestHandler(t, s))
	defer srv.Close()

	pane, err := s.Manager.CreatePane("p1", proto.PaneKindClaude, 80, 24)
	if err != nil {
		t.Fatalf("spawn claude pane: %v", err)
	}
	t.Cleanup(func() { _ = s.Manager.DeletePane("p1", pane.ID) })
	launchID, _ := pane.CurrentSession()

	nested := sessions.NewUUID()
	body := []byte(`{"project_id":"p1","hook_event_name":"SessionStart","source":"startup","session_id":"` + nested + `"}`)
	if code := postAgentEvent(t, srv.URL, pane, "?kind=session_start&agent=claude-code", body); code != 200 {
		t.Fatalf("status = %d, want 200", code)
	}
	if got, _ := pane.CurrentSession(); got != launchID {
		t.Fatalf("a startup event rebound the pane to %q", got)
	}

	switched := sessions.NewUUID()
	body = []byte(`{"project_id":"p1","hook_event_name":"SessionStart","source":"resume","session_id":"` + switched + `"}`)
	if code := postAgentEvent(t, srv.URL, pane, "?kind=session_start&agent=claude-code", body); code != 200 {
		t.Fatalf("status = %d, want 200", code)
	}
	if got, _ := pane.CurrentSession(); got != switched {
		t.Fatalf("pane session = %q, want the resumed %q", got, switched)
	}
	row, ok, _ := store.Get("p1", switched)
	if !ok || !row.WasLive || row.LastPaneID != pane.ID {
		t.Errorf("index row not bound to the pane: ok=%v row=%+v", ok, row)
	}
	if old, _, _ := store.Get("p1", launchID); old.WasLive {
		t.Errorf("launch row still live after the switch")
	}
}
