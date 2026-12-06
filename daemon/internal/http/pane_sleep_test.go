package http

import (
	nethttp "net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/rudie-verweij/reck-connect/proto"
)

// #283: the close-orchestrator dialog can put one chat to sleep now.
// Putting a running chat to sleep is covered in pty (HibernatePane); this
// server's stand-in claude exits at once, so here the pane is not running.
func TestSleepPaneEndpoint(t *testing.T) {
	s, _, _ := newServerWithSessions(t)
	srv := httptest.NewServer(newTestHandler(t, s))
	defer srv.Close()
	pane, err := s.Manager.CreatePane("p1", proto.PaneKindClaude, 80, 24)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = s.Manager.DeletePane("p1", pane.ID)
		time.Sleep(50 * time.Millisecond)
	})
	post := func(projectID, paneID string) int {
		t.Helper()
		req, _ := nethttp.NewRequest("POST", srv.URL+"/projects/"+projectID+"/panes/"+paneID+"/sleep", nil)
		resp, err := nethttp.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return resp.StatusCode
	}
	if code := post("p1", "p_nope"); code != nethttp.StatusNotFound {
		t.Fatalf("unknown pane = %d, want 404", code)
	}
	if code := post("other", pane.ID); code != nethttp.StatusNotFound {
		t.Fatalf("wrong project = %d, want 404", code)
	}
	time.Sleep(100 * time.Millisecond) // the stand-in has exited
	if code := post("p1", pane.ID); code != nethttp.StatusConflict {
		t.Fatalf("a pane that is not running = %d, want 409", code)
	}
}
