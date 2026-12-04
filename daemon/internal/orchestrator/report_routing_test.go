package orchestrator

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"nhooyr.io/websocket"

	"github.com/rudie-verweij/reck-connect/daemon/internal/chats"
	"github.com/rudie-verweij/reck-connect/daemon/internal/events"
	"github.com/rudie-verweij/reck-connect/daemon/internal/pty"
	"github.com/rudie-verweij/reck-connect/daemon/internal/summaries"
	"github.com/rudie-verweij/reck-connect/proto"
)

// The other machine in these tests: a satellite whose local daemon has
// one chat, remoteChat.
const (
	remoteMachine = "local:0000000a"
	remoteChat    = remoteMachine + "|p9|s:9"
)

// fakeSatellite connects to the controller's channel as remoteMachine,
// answers chats.list and pane.input, and records every pane.input.
type fakeSatellite struct {
	conn *websocket.Conn
	mu   sync.Mutex
	sent []proto.ChatSendRequest
}

func connectSatellite(t *testing.T, ctl *Controller) *fakeSatellite {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		_ = ctl.Peers().Serve(r.Context(), conn)
	}))
	t.Cleanup(srv.Close)
	c, _, err := websocket.Dial(ctx, strings.Replace(srv.URL, "http", "ws", 1), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close(websocket.StatusNormalClosure, "") })
	c.SetReadLimit(1 << 22)
	s := &fakeSatellite{conn: c}
	send(t, c, proto.OrchHello{Type: "hello", Machine: remoteMachine})
	go s.serve()
	waitFor(t, "satellite hello", func() bool {
		for _, m := range ctl.Peers().Machines() {
			if m == remoteMachine {
				return true
			}
		}
		return false
	})
	return s
}

func (s *fakeSatellite) serve() {
	for {
		_, data, err := s.conn.Read(context.Background())
		if err != nil {
			return
		}
		var req proto.OrchBridgeRequest
		if json.Unmarshal(data, &req) != nil || req.Type != "bridge_request" {
			continue
		}
		result := `{}`
		switch req.Op {
		case proto.OrchOpChatsList:
			result = `{"chats":[{"id":"` + remoteChat + `","machine":"` + remoteMachine + `","project_id":"p9","project_name":"P9","name":"far","kind":"claude","state":"running"}]}`
		case proto.OrchOpPaneInput:
			var in proto.ChatSendRequest
			_ = json.Unmarshal(req.Args, &in)
			s.mu.Lock()
			s.sent = append(s.sent, in)
			s.mu.Unlock()
			result = `{"queued":false}`
		}
		resp, _ := json.Marshal(proto.OrchBridgeResponse{Type: "bridge_response", ID: req.ID, OK: true, Result: json.RawMessage(result)})
		_ = s.conn.Write(context.Background(), websocket.MessageText, resp)
	}
}

func (s *fakeSatellite) lastSent(t *testing.T) proto.ChatSendRequest {
	t.Helper()
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.sent) == 0 {
		t.Fatal("nothing was sent over the bridge")
	}
	return s.sent[len(s.sent)-1]
}

// relay carries reports to the controller the way the satellite does.
func (s *fakeSatellite) relay(t *testing.T, reports ...proto.ChatReport) {
	t.Helper()
	send(t, s.conn, proto.OrchReports{Type: "reports", Reports: reports})
}

func hasReport(p *pty.Pane, line string) bool {
	return strings.Contains(string(p.ReplayTail(1<<16)), line)
}

// A daemon delivers a report only to its own orchestrators: every daemon
// has a "main", and the other machine's main is not this one.
func TestReport_OnlyForOrchestratorsOnThisMachine(t *testing.T) {
	e := newEnv(t)
	first, info, b := e.second(t, "Research")
	first.RecordEvent(events.Event{Kind: events.KindSessionStart, At: time.Now()})
	b.RecordEvent(events.Event{Kind: events.KindSessionStart, At: time.Now()})
	e.ctl.SetReportTiming(20*time.Millisecond, 20*time.Millisecond)

	e.ctl.Report(proto.ChatReport{Orchestrator: FirstID, OrchestratorMachine: remoteMachine, Project: "P1", ChatName: "theirs", Outcome: "finished"})
	e.ctl.Report(proto.ChatReport{Orchestrator: info.ID, OrchestratorMachine: remoteMachine, Project: "P1", ChatName: "theirs2", Outcome: "finished"})
	e.ctl.Report(proto.ChatReport{Orchestrator: info.ID, OrchestratorMachine: "station", Project: "P1", ChatName: "ours", Outcome: "finished"})
	waitOutput(t, b, "[reck report] P1 / ours")
	time.Sleep(200 * time.Millisecond)
	if hasReport(first, "[reck report] P1 / ") || hasReport(b, "[reck report] P1 / theirs") {
		t.Fatal("a report for an orchestrator on another machine must not be delivered here")
	}
}

// A report that names no machine comes from a daemon older than this
// rule. It goes to the first orchestrator only when the first was the
// last to send into that chat over the bridge; otherwise it is dropped,
// since it may belong to another orchestrator.
func TestReport_WithoutMachine_OnlyWhenTheFirstSentIt(t *testing.T) {
	e := newEnv(t)
	first, info, b := e.second(t, "Research")
	first.RecordEvent(events.Event{Kind: events.KindSessionStart, At: time.Now()})
	b.RecordEvent(events.Event{Kind: events.KindSessionStart, At: time.Now()})
	e.ctl.SetReportTiming(20*time.Millisecond, 20*time.Millisecond)
	sat := connectSatellite(t, e.ctl)

	legacy := proto.ChatReport{ChatID: remoteChat, Project: "P1", ChatName: "old", Outcome: "finished"}
	e.ctl.Report(legacy) // nobody here sent into it
	if _, err := e.ctl.ToolsFor(info.ID).SendMessage(ctx, remoteChat, "go"); err != nil {
		t.Fatal(err)
	}
	e.ctl.Report(legacy) // the second sent it: may not go to the first
	time.Sleep(200 * time.Millisecond)
	if hasReport(first, "[reck report] P1 / old") || hasReport(b, "[reck report] P1 / old") {
		t.Fatal("a report without a machine must be dropped unless the first orchestrator sent the turn")
	}
	if _, err := e.ctl.Tools().SendMessage(ctx, remoteChat, "go"); err != nil {
		t.Fatal(err)
	}
	_ = sat
	e.ctl.Report(legacy)
	waitOutput(t, first, "[reck report] P1 / old")
}

// End to end across the bridge: a turn a non-first orchestrator sends to
// the other machine is reported to it alone; a turn the other machine's
// own "main" started never reaches this daemon's "main".
func TestReportsAcrossTheBridge_ReachOnlyTheirOrchestrator(t *testing.T) {
	e := newEnv(t)
	first, info, b := e.second(t, "Research")
	first.RecordEvent(events.Event{Kind: events.KindSessionStart, At: time.Now()})
	b.RecordEvent(events.Event{Kind: events.KindSessionStart, At: time.Now()})
	e.ctl.SetReportTiming(20*time.Millisecond, 20*time.Millisecond)
	sat := connectSatellite(t, e.ctl)

	if _, err := e.ctl.ToolsFor(info.ID).SendMessage(ctx, remoteChat, "build it"); err != nil {
		t.Fatal(err)
	}
	req := sat.lastSent(t)
	if req.Orchestrator != info.ID || req.OrchestratorMachine != "station" {
		t.Fatalf("pane.input must name the sender and its machine: %+v", req)
	}

	// The other machine's daemon records the turn as /chats/send does and
	// its scheduler reports it; the satellite relays every report.
	chat, _ := e.chatPane(t)
	relayed := &summaries.Scheduler{Report: func(r proto.ChatReport) { sat.relay(t, r) }}
	needsYou := func() {
		chats.NewEventReporter(e.mgr, relayed, remoteMachine)(chat, events.Event{
			Kind: events.KindPermissionRequest, At: time.Now(),
			Data: json.RawMessage(`{"tool_name":"Bash","tool_input":{"command":"make"}}`),
		})
	}
	chat.MarkOrchestratorTurn(time.Now(), pty.Sender{ID: req.Orchestrator, Machine: req.OrchestratorMachine})
	needsYou()
	waitOutput(t, b, "[reck report] P1 / ")
	time.Sleep(200 * time.Millisecond)
	if hasReport(first, "[reck report] P1 / ") {
		t.Fatal("the first orchestrator must not get the second's report")
	}

	// The other machine's own main starts a turn in the same chat.
	chat.MarkOrchestratorTurn(time.Now(), pty.Sender{ID: FirstID, Machine: remoteMachine})
	needsYou()
	time.Sleep(400 * time.Millisecond)
	if hasReport(first, "[reck report] P1 / ") {
		t.Fatal("the other machine's main's report reached this daemon's main")
	}
}
