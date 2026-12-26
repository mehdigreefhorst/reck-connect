package orchestrator

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"nhooyr.io/websocket"

	"github.com/rudie-verweij/reck-connect/daemon/internal/chats"
	"github.com/rudie-verweij/reck-connect/daemon/internal/events"
	"github.com/rudie-verweij/reck-connect/daemon/internal/pty"
	"github.com/rudie-verweij/reck-connect/proto"
)

// agentTakesSubmits plays a quick agent turn for the stand-in agent: when
// text typed into the pane is submitted it records user_prompt and then
// stop, as Claude Code's hooks would. Without it a send to an idle chat
// never sees proof that the chat took it (chats.ErrNotSubmitted).
func agentTakesSubmits(t *testing.T, p *pty.Pane) {
	t.Helper()
	done := make(chan struct{})
	t.Cleanup(func() { close(done) })
	go func() {
		wasTyped := false
		for {
			select {
			case <-done:
				return
			case <-time.After(5 * time.Millisecond):
			}
			_, typed := p.UnsubmittedInputAt()
			if wasTyped && !typed {
				p.RecordEvent(events.Event{Kind: events.KindUserPrompt, At: time.Now()})
				p.RecordEvent(events.Event{Kind: events.KindStop, At: time.Now()})
			}
			wasTyped = typed
		}
	}()
}

func TestLocalBackend_CreateSendResumeClose(t *testing.T) {
	e := newEnv(t)
	b := NewLocalBackend(e.mgr, chats.NewManagerLister(e.mgr, "station"))
	if b.Machine() != "station" {
		t.Fatalf("machine = %q", b.Machine())
	}
	if _, err := b.CreatePane(ctx, ProjectID, "", nil); err == nil {
		t.Fatal("the orchestrator's own project must be refused")
	}
	paneID, err := b.CreatePane(ctx, "p1", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	pane, _ := e.mgr.PaneByID(paneID)
	waitOutput(t, pane, "ENV:")
	list, err := b.ListChats(ctx, chats.Filter{ProjectID: "p1"})
	if err != nil || len(list) != 1 || list[0].PaneID != paneID {
		t.Fatalf("list: %+v %v", list, err)
	}
	chatID := list[0].ID

	pane.RecordEvent(events.Event{Kind: events.KindSessionStart, At: time.Now()})
	agentTakesSubmits(t, pane)
	if queued, err := b.Send(ctx, chatID, "hello chat", "", false); err != nil || queued {
		t.Fatalf("send: %v %v", queued, err)
	}
	waitOutput(t, pane, "hello chat")

	if projects, err := b.ListProjects(ctx); err != nil || len(projects) != 1 || projects[0].ID != "p1" {
		t.Fatalf("projects: %+v %v", projects, err)
	}

	sid, _ := pane.CurrentSession()
	if err := b.ClosePane(ctx, "p1", paneID); err != nil {
		t.Fatal(err)
	}
	pane.WaitForExit(2 * time.Second)
	// Give the closed session a transcript so it can be resumed.
	e.writeTranscriptIn(t, e.mgr.Projects()[0].Cwd, sid)
	resumed, err := b.ResumeChat(ctx, chatID)
	if err != nil {
		t.Fatal(err)
	}
	rp, _ := e.mgr.PaneByID(resumed)
	if out := waitOutput(t, rp, "ENV:"); !strings.Contains(out, "--resume "+sid) {
		t.Fatalf("resume argv: %s", out)
	}
	if _, err := b.ResumeChat(ctx, "local:x|p1|s:"+sid); !errors.Is(err, chats.ErrOtherMachine) {
		t.Fatalf("a chat of another machine: %v", err)
	}
}

// TestPeerBackend_OpsAndArgs pins the bridge contract the satellite
// implements: the ten operation names and the argument each carries.
func TestPeerBackend_OpsAndArgs(t *testing.T) {
	e := newPeerEnv(t)
	c := e.hello(t, "local:mbp")
	type seen struct{ op, args string }
	got := make(chan seen, 16)
	go func() {
		for {
			_, data, err := c.Read(context.Background())
			if err != nil {
				return
			}
			var req proto.OrchBridgeRequest
			if json.Unmarshal(data, &req) != nil || req.Type != "bridge_request" {
				continue
			}
			got <- seen{req.Op, string(req.Args)}
			result := `{}`
			switch req.Op {
			case "chats.list":
				result = `{"chats":[{"id":"local:mbp|n|s:1","name":"c"}]}`
			case "chats.search":
				result = `{"hits":[{"chat":{"id":"x"},"snippet":"s"}],"truncated":true}`
			case "chats.read":
				result = `{"chat":{"id":"x"},"messages":[{"role":"user","text":"t"}]}`
			case "projects.list":
				result = `{"projects":[{"id":"n","name":"n"}]}`
			case "pane.create", "pane.resume":
				result = `{"pane_id":"pp"}`
			case "pane.input":
				result = `{"queued":true}`
			}
			resp, _ := json.Marshal(proto.OrchBridgeResponse{Type: "bridge_response", ID: req.ID, OK: true, Result: json.RawMessage(result)})
			_ = c.Write(context.Background(), websocket.MessageText, resp)
		}
	}()
	b := NewPeerBackend(e.peers, "local:mbp", "station")
	expect := func(op, args string) {
		t.Helper()
		select {
		case s := <-got:
			if s.op != op || s.args != args {
				t.Fatalf("got %s %s, want %s %s", s.op, s.args, op, args)
			}
		case <-time.After(3 * time.Second):
			t.Fatalf("no request for %s", op)
		}
	}
	if list, err := b.ListChats(ctx, chats.Filter{ProjectID: "n", States: []proto.ChatState{proto.ChatStateClosed}}); err != nil || len(list) != 1 {
		t.Fatalf("%v %v", list, err)
	}
	expect("chats.list", `{"project_id":"n","states":["closed"]}`)
	if hits, truncated, err := b.SearchChats(ctx, "q", 20, nil); err != nil || len(hits) != 1 || !truncated {
		t.Fatalf("%v %v %v", hits, truncated, err)
	}
	expect("chats.search", `{"q":"q","limit":20}`)
	if _, _, err := b.SearchChats(ctx, "q", 20, []string{"a", "b"}); err != nil {
		t.Fatal(err)
	}
	expect("chats.search", `{"q":"q","limit":20,"projects":["a","b"]}`)
	if r, err := b.ReadChat(ctx, "x", 5); err != nil || len(r.Messages) != 1 {
		t.Fatalf("%v %v", r, err)
	}
	expect("chats.read", `{"chat_id":"x","messages":5}`)
	if ps, err := b.ListProjects(ctx); err != nil || len(ps) != 1 {
		t.Fatalf("%v %v", ps, err)
	}
	expect("projects.list", `{}`)
	if id, err := b.CreatePane(ctx, "n", "fix-login", &proto.ChatStart{Model: "opus"}); err != nil || id != "pp" {
		t.Fatalf("%v %v", id, err)
	}
	expect("pane.create", `{"project_id":"n","name":"fix-login","start":{"model":"opus"}}`)
	if id, err := b.ResumeChat(ctx, "local:mbp|n|s:1"); err != nil || id != "pp" {
		t.Fatalf("%v %v", id, err)
	}
	expect("pane.resume", `{"chat_id":"local:mbp|n|s:1"}`)
	if err := b.ClosePane(ctx, "n", "pp"); err != nil {
		t.Fatal(err)
	}
	expect("pane.close", `{"project_id":"n","pane_id":"pp"}`)
	if queued, err := b.Send(ctx, "local:mbp|n|s:1", "hi", "", false); err != nil || !queued {
		t.Fatalf("%v %v", queued, err)
	}
	expect("pane.input", `{"chat_id":"local:mbp|n|s:1","text":"hi","orchestrator_machine":"station"}`)
	// The orchestrator that sends is named, so the other machine reports
	// the turn back to it.
	if _, err := b.Send(ctx, "local:mbp|n|s:1", "hi", "o-12345678", false); err != nil {
		t.Fatal(err)
	}
	expect("pane.input", `{"chat_id":"local:mbp|n|s:1","text":"hi","orchestrator":"o-12345678","orchestrator_machine":"station"}`)
	if err := b.UnarchiveProject(ctx, "n"); err != nil {
		t.Fatal(err)
	}
	expect("project.unarchive", `{"project_id":"n"}`)
}

func TestController_ToolsSeeKnownAndLiveMachines(t *testing.T) {
	e := newEnv(t)
	live, missing := e.ctl.Tools().Remote()
	if len(live) != 0 || len(missing) != 0 {
		t.Fatalf("no satellites yet: %v %v", live, missing)
	}
	if e.ctl.Tools().Local.Machine() != "station" || e.ctl.Tools().View != e.ctl.View() {
		t.Fatal("tools must be wired to this daemon and its view")
	}
}
