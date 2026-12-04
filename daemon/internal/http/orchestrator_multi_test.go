package http

import (
	"encoding/json"
	nethttp "net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/rudie-verweij/reck-connect/daemon/internal/events"
	"github.com/rudie-verweij/reck-connect/daemon/internal/orchestrator"
	"github.com/rudie-verweij/reck-connect/daemon/internal/pty"
	"github.com/rudie-verweij/reck-connect/proto"
)

func doJSON(t *testing.T, method, url, body string, into any) int {
	t.Helper()
	req, _ := nethttp.NewRequest(method, url, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	resp, err := nethttp.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if into != nil && resp.StatusCode == 200 {
		if err := json.NewDecoder(resp.Body).Decode(into); err != nil {
			t.Fatal(err)
		}
	}
	return resp.StatusCode
}

func TestOrchestratorListRoutes(t *testing.T) {
	s, _ := newServerWithReporting(t)
	withOrchestrator(t, s)
	srv := httptest.NewServer(newTestHandler(t, s))
	defer srv.Close()

	var list proto.OrchestratorList
	if code := doJSON(t, "GET", srv.URL+"/orchestrator/list", "", &list); code != 200 {
		t.Fatalf("list: %d", code)
	}
	if len(list.Orchestrators) != 1 || list.Orchestrators[0].ID != orchestrator.FirstID || !list.Orchestrators[0].First {
		t.Fatalf("list = %+v", list)
	}
	var created proto.OrchestratorInfo
	if code := doJSON(t, "POST", srv.URL+"/orchestrator/create", `{"name":"Research"}`, &created); code != 200 {
		t.Fatalf("create: %d", code)
	}
	if created.ID == "" || created.Name != "Research" {
		t.Fatalf("created = %+v", created)
	}
	if code := doJSON(t, "POST", srv.URL+"/orchestrator/create", `{"name":""}`, nil); code != 400 {
		t.Errorf("empty name: want 400, got %d", code)
	}
	if code := doJSON(t, "PATCH", srv.URL+"/orchestrator/"+created.ID, `{"name":"Ops"}`, nil); code != 200 {
		t.Fatalf("rename: %d", code)
	}

	// open, view/remove and reset name the orchestrator.
	var a, b proto.OrchestratorOpenResponse
	doJSON(t, "POST", srv.URL+"/orchestrator/open", `{}`, &a)
	if code := doJSON(t, "POST", srv.URL+"/orchestrator/open", `{"orchestrator":"`+created.ID+`"}`, &b); code != 200 {
		t.Fatalf("open second: %d", code)
	}
	if a.PaneID == "" || b.PaneID == "" || a.PaneID == b.PaneID || b.Orchestrator != created.ID || a.Orchestrator != orchestrator.FirstID {
		t.Fatalf("open: %+v %+v", a, b)
	}
	if code := doJSON(t, "POST", srv.URL+"/orchestrator/open", `{"orchestrator":"o-00000000"}`, nil); code != 404 {
		t.Errorf("open unknown: want 404, got %d", code)
	}
	s.Orchestrator.ViewFor(created.ID).Place("station|p1|s:x")
	s.Orchestrator.View().Place("station|p1|s:x")
	if code := doJSON(t, "POST", srv.URL+"/orchestrator/view/remove", `{"chat_id":"station|p1|s:x","orchestrator":"`+created.ID+`"}`, nil); code != 200 {
		t.Fatalf("view remove: %d", code)
	}
	if len(s.Orchestrator.ViewFor(created.ID).Placed()) != 0 || len(s.Orchestrator.View().Placed()) != 1 {
		t.Fatal("view/remove must touch the named orchestrator's view only")
	}

	doJSON(t, "GET", srv.URL+"/orchestrator/list", "", &list)
	if len(list.Orchestrators) != 2 || list.Orchestrators[1].Name != "Ops" || list.Orchestrators[1].PaneID != b.PaneID {
		t.Fatalf("list = %+v", list)
	}
	if code := doJSON(t, "DELETE", srv.URL+"/orchestrator/"+orchestrator.FirstID, "", nil); code != 400 {
		t.Errorf("removing the first: want 400, got %d", code)
	}
	if code := doJSON(t, "DELETE", srv.URL+"/orchestrator/o-00000000", "", nil); code != 404 {
		t.Errorf("removing unknown: want 404, got %d", code)
	}
	if code := doJSON(t, "DELETE", srv.URL+"/orchestrator/"+created.ID, "", nil); code != 200 {
		t.Fatalf("remove: %d", code)
	}
	doJSON(t, "GET", srv.URL+"/orchestrator/list", "", &list)
	if len(list.Orchestrators) != 1 {
		t.Fatalf("after remove: %+v", list)
	}
}

// Each orchestrator's own token opens the tools endpoint, and only that.
func TestMCPRoute_EveryOrchestratorsOwnCredential(t *testing.T) {
	s, _ := newServerWithReporting(t)
	withOrchestrator(t, s)
	info, err := s.Orchestrator.Create("Research")
	if err != nil {
		t.Fatal(err)
	}
	raw := httptest.NewServer(s.Router())
	defer raw.Close()
	tok := s.Orchestrator.TokenFor(info.ID)
	if code := mcpPost(t, raw.URL, tok); code != 200 {
		t.Fatalf("second orchestrator's token: %d", code)
	}
	req, _ := nethttp.NewRequest("GET", raw.URL+"/orchestrator/list", nil)
	req.Header.Set("Authorization", "Bearer "+tok)
	resp, err := nethttp.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 401 {
		t.Errorf("an orchestrator token must not work on other routes: %d", resp.StatusCode)
	}
	if err := s.Orchestrator.Remove(info.ID); err != nil {
		t.Fatal(err)
	}
	if code := mcpPost(t, raw.URL, tok); code != 401 {
		t.Errorf("a removed orchestrator's token: want 401, got %d", code)
	}
}

// The bridge's pane.input names the orchestrator, so a turn sent into a
// chat on this machine by the other machine's orchestrator is reported to
// that one.
func TestChatsSend_RecordsOrchestrator(t *testing.T) {
	s, pane := newServerWithReporting(t)
	srv := httptest.NewServer(newTestHandler(t, s))
	defer srv.Close()
	if code := postAgentEvent(t, srv.URL, pane, "?kind=session_start&agent=claude-code", []byte(`{"project_id":"p1"}`)); code != 200 {
		t.Fatalf("session_start: %d", code)
	}
	agentTakesSubmits(t, pane)
	sid, _ := pane.CurrentSession()
	id := "station|p1|s:" + sid
	// A bad machine id is refused.
	bad, _ := json.Marshal(proto.ChatSendRequest{ChatID: id, Text: "go", Orchestrator: "o-0000000b", OrchestratorMachine: "station|x"})
	if code, _ := postJSONStatus(t, srv.URL+"/chats/send", string(bad)); code != 400 {
		t.Fatalf("a bad orchestrator machine: %d, want 400", code)
	}
	body, _ := json.Marshal(proto.ChatSendRequest{ChatID: id, Text: "go", Orchestrator: "o-0000000b", OrchestratorMachine: "local:0000000a"})
	if code, raw := postJSONStatus(t, srv.URL+"/chats/send", string(body)); code != 200 {
		t.Fatalf("send: %d %s", code, raw)
	}
	if got := pane.LastTurn().Orchestrator; got != (pty.Sender{ID: "o-0000000b", Machine: "local:0000000a"}) {
		t.Fatalf("turn orchestrator = %+v", got)
	}
}

// agentTakesSubmits plays the stand-in agent's UserPromptSubmit hook, so a
// send counts as submitted (see chats.Submit).
func agentTakesSubmits(t *testing.T, pane *pty.Pane) {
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
			_, typed := pane.UnsubmittedInputAt()
			if wasTyped && !typed {
				pane.RecordEvent(events.Event{Kind: events.KindUserPrompt, At: time.Now()})
			}
			wasTyped = typed
		}
	}()
}
