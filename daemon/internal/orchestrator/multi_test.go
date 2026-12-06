package orchestrator

import (
	"encoding/json"
	"errors"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/rudie-verweij/reck-connect/daemon/internal/chats"
	"github.com/rudie-verweij/reck-connect/daemon/internal/events"
	"github.com/rudie-verweij/reck-connect/daemon/internal/pty"
	"github.com/rudie-verweij/reck-connect/daemon/internal/summaries"
	"github.com/rudie-verweij/reck-connect/proto"
)

// second creates an orchestrator next to the first and starts both.
func (e *env) second(t *testing.T, name string) (first *pty.Pane, info Info, p *pty.Pane) {
	t.Helper()
	first, err := e.ctl.EnsureWith(80, 24, []string{"--remote-control"})
	if err != nil {
		t.Fatal(err)
	}
	waitOutput(t, first, "ENV:")
	info, err = e.ctl.Create(name)
	if err != nil {
		t.Fatal(err)
	}
	p, err = e.ctl.EnsureFor(info.ID, 80, 24, []string{"--remote-control"})
	if err != nil {
		t.Fatal(err)
	}
	waitOutput(t, p, "ENV:")
	return first, info, p
}

// chatPane is a regular Claude chat in project p1 with a transcript, up
// and ready for input.
func (e *env) chatPane(t *testing.T) (*pty.Pane, string) {
	t.Helper()
	p, err := e.mgr.CreatePane("p1", proto.PaneKindClaude, 80, 24)
	if err != nil {
		t.Fatal(err)
	}
	waitOutput(t, p, "ENV:")
	p.RecordEvent(events.Event{Kind: events.KindSessionStart, At: time.Now()})
	sid, _ := p.CurrentSession()
	e.writeTranscriptIn(t, filepath.Join(e.home, "proj"), sid)
	return p, chats.MakeID("station", "p1", "", sid)
}

func TestCreateSecondOrchestrator(t *testing.T) {
	e := newEnv(t)
	first, info, p := e.second(t, "Research")
	if info.ID == FirstID || info.ID == "" || info.Name != "Research" || info.First {
		t.Fatalf("info = %+v", info)
	}
	if p.ID == first.ID || p.ProjectID != ProjectID {
		t.Fatalf("the second orchestrator needs its own pane in the hidden project: %s %s", p.ID, p.ProjectID)
	}
	sidA, _ := first.CurrentSession()
	sidB, _ := p.CurrentSession()
	if sidA == "" || sidA == sidB {
		t.Fatalf("each orchestrator needs its own session: %q %q", sidA, sidB)
	}
	tokB := e.ctl.TokenFor(info.ID)
	if len(tokB) < 32 || tokB == e.ctl.Token() {
		t.Fatalf("each orchestrator needs its own credential: %q", tokB)
	}
	out := waitOutput(t, p, "ENV:")
	for _, want := range []string{"--remote-control", "--dangerously-skip-permissions", "--mcp-config " + filepath.Join(e.ctl.Folder(), "mcp.json"), "--append-system-prompt"} {
		if !strings.Contains(out, want) {
			t.Errorf("argv lacks %q: %s", want, out)
		}
	}
	if !strings.Contains(out, "ENV:"+tokB+"|unset") {
		t.Errorf("the second orchestrator must get its own token and no DAEMON_TOKEN: %s", out)
	}
	if !e.mgr.PaneKeepAwake(p) {
		t.Error("every orchestrator pane must be keep-awake")
	}
	list := e.ctl.List()
	if len(list) != 2 || list[0].ID != FirstID || !list[0].First || list[1].ID != info.ID || list[1].PaneID != p.ID {
		t.Fatalf("list = %+v", list)
	}
	if got, ok := e.ctl.PaneFor(info.ID); !ok || got.ID != p.ID {
		t.Fatal("PaneFor must find the second orchestrator's pane")
	}
	if got, ok := e.ctl.Pane(); !ok || got.ID != first.ID {
		t.Fatal("Pane() is still the first orchestrator's")
	}
	// The list survives a daemon restart.
	again := e.newController(t).List()
	if len(again) != 2 || again[1].ID != info.ID || again[1].Name != "Research" {
		t.Fatalf("after restart: %+v", again)
	}
	if e.newController(t).TokenFor(info.ID) != tokB {
		t.Fatal("the second orchestrator's token must survive a restart")
	}
}

func TestCreateOrchestrator_NameIsValidated(t *testing.T) {
	e := newEnv(t)
	for _, bad := range []string{"", "   ", strings.Repeat("x", MaxNameChars+1), "a\x1bb"} {
		if _, err := e.ctl.Create(bad); !errors.Is(err, ErrInvalidName) {
			t.Errorf("Create(%q): want ErrInvalidName, got %v", bad, err)
		}
	}
	info, err := e.ctl.Create("  Ops  ")
	if err != nil || info.Name != "Ops" {
		t.Fatalf("create: %+v %v", info, err)
	}
	if err := e.ctl.Rename(info.ID, "Ops two"); err != nil {
		t.Fatal(err)
	}
	if err := e.ctl.Rename(FirstID, "Home"); err != nil {
		t.Fatal(err)
	}
	if l := e.newController(t).List(); l[0].Name != "Home" || l[1].Name != "Ops two" {
		t.Fatalf("renames must persist: %+v", l)
	}
	if err := e.ctl.Rename("nope", "x"); !errors.Is(err, ErrUnknownOrchestrator) {
		t.Errorf("rename unknown: %v", err)
	}
}

// A turn an orchestrator starts is reported into that orchestrator's pane
// only: the full path from its tool call to the report.
func TestReportGoesToStartingOrchestrator(t *testing.T) {
	e := newEnv(t)
	first, info, b := e.second(t, "Research")
	first.RecordEvent(events.Event{Kind: events.KindSessionStart, At: time.Now()})
	b.RecordEvent(events.Event{Kind: events.KindSessionStart, At: time.Now()})
	e.ctl.SetReportTiming(20*time.Millisecond, 20*time.Millisecond)

	chat, chatID := e.chatPane(t)
	agentTakesSubmits(t, chat)
	agentTakesSubmits(t, b)
	if _, err := e.ctl.ToolsFor(info.ID).SendMessage(ctx, chatID, "build it"); err != nil {
		t.Fatal(err)
	}
	if got := chat.LastTurn(); got.Orchestrator != (pty.Sender{ID: info.ID, Machine: "station"}) {
		t.Fatalf("the chat's turn must name orchestrator %s: %+v", info.ID, got)
	}
	sched := &summaries.Scheduler{Report: e.ctl.Report}
	chats.NewEventReporter(e.mgr, sched, "station")(chat, events.Event{
		Kind: events.KindPermissionRequest, At: time.Now(),
		Data: json.RawMessage(`{"tool_name":"Bash","tool_input":{"command":"make"}}`),
	})
	// (The role prompt the fake agent echoes mentions "[reck report]"
	// too; a delivered report names the project.)
	waitOutput(t, b, "[reck report] P1 / ")
	time.Sleep(200 * time.Millisecond)
	if strings.Contains(string(first.ReplayTail(1<<16)), "[reck report] P1 / ") {
		t.Fatal("the first orchestrator must not get a report for a turn the second started")
	}
}

func TestReport_UnknownOrRemovedOrchestratorIsDropped(t *testing.T) {
	e := newEnv(t)
	first, info, _ := e.second(t, "Research")
	first.RecordEvent(events.Event{Kind: events.KindSessionStart, At: time.Now()})
	e.ctl.SetReportTiming(20*time.Millisecond, 20*time.Millisecond)
	if err := e.ctl.Remove(info.ID); err != nil {
		t.Fatal(err)
	}
	e.ctl.Report(proto.ChatReport{Orchestrator: info.ID, OrchestratorMachine: "station", Project: "P1", ChatName: "x", Outcome: "finished"})
	e.ctl.Report(proto.ChatReport{Orchestrator: "o-nobody", OrchestratorMachine: "station", Project: "P1", ChatName: "y", Outcome: "finished"})
	time.Sleep(200 * time.Millisecond)
	if strings.Contains(string(first.ReplayTail(1<<16)), "[reck report] P1 / ") {
		t.Fatal("a report for another orchestrator must never reach the first")
	}
	e.ctl.Report(proto.ChatReport{Orchestrator: FirstID, OrchestratorMachine: "station", Project: "P1", ChatName: "z", Outcome: "finished"})
	waitOutput(t, first, "[reck report] P1 / z")
}

// The daemon learns which orchestrator called a tool from the credential,
// which the model cannot choose: each orchestrator has its own token.
func TestMCPCallCarriesOrchestratorID(t *testing.T) {
	e := newEnv(t)
	_, info, _ := e.second(t, "Research")
	chat, chatID := e.chatPane(t)
	agentTakesSubmits(t, chat)
	srv := httptest.NewServer(e.ctl.MCPHandler())
	defer srv.Close()

	send := func(token string) int {
		code, resp := rpc(t, srv.URL, token, "tools/call", map[string]any{"name": "send_message",
			"arguments": map[string]any{"chat": chatID, "text": "hi"}})
		if code == 200 {
			if text, isErr := toolText(t, resp); isErr {
				t.Fatalf("send_message: %s", text)
			}
		}
		return code
	}
	if code := send(e.ctl.TokenFor(info.ID)); code != 200 {
		t.Fatalf("second orchestrator's token: %d", code)
	}
	if got := chat.LastTurn().Orchestrator.ID; got != info.ID {
		t.Fatalf("the turn must be the second orchestrator's, got %q", got)
	}
	chat.RecordEvent(events.Event{Kind: events.KindStop, At: time.Now()})
	if code := send(e.ctl.Token()); code != 200 {
		t.Fatalf("first orchestrator's token: %d", code)
	}
	if got := chat.LastTurn().Orchestrator.ID; got != FirstID {
		t.Fatalf("the turn must be the first orchestrator's, got %q", got)
	}
	// Both sends placed the chat in each sender's view (#283); clear them
	// so the place below shows where it goes.
	e.ctl.View().Remove(chatID)
	e.ctl.ViewFor(info.ID).Remove(chatID)
	// A place goes into the caller's own view.
	code, _ := rpc(t, srv.URL, e.ctl.TokenFor(info.ID), "tools/call", map[string]any{"name": "place_chat", "arguments": map[string]any{"chat": chatID}})
	if code != 200 || !contains(e.ctl.ViewFor(info.ID).Placed(), chatID) || contains(e.ctl.View().Placed(), chatID) {
		t.Fatalf("place must go to the caller's view only: %d first=%v second=%v", code, e.ctl.View().Placed(), e.ctl.ViewFor(info.ID).Placed())
	}
	for name, tok := range map[string]string{"none": "", "daemon token": "daemon-secret-must-not-leak", "prefix": e.ctl.TokenFor(info.ID)[:20]} {
		if code, _ := rpc(t, srv.URL, tok, "tools/list", map[string]any{}); code != 401 {
			t.Errorf("%s: want 401, got %d", name, code)
		}
	}
}

// An orchestrator's tools cannot message, read, close or place another
// orchestrator's chat, nor its own.
func TestOrchestratorTools_CannotReachAnyOrchestrator(t *testing.T) {
	e := newEnv(t)
	first, info, b := e.second(t, "Research")
	first.RecordEvent(events.Event{Kind: events.KindSessionStart, At: time.Now()})
	b.RecordEvent(events.Event{Kind: events.KindSessionStart, At: time.Now()})
	sidA, _ := first.CurrentSession()
	sidB, _ := b.CurrentSession()
	ids := []string{chats.MakeID("station", ProjectID, "", sidA), chats.MakeID("station", ProjectID, "", sidB)}
	for _, tools := range []*Tools{e.ctl.Tools(), e.ctl.ToolsFor(info.ID)} {
		for _, id := range ids {
			if _, err := tools.SendMessage(ctx, id, "hello"); err == nil {
				t.Errorf("send to %s must be refused", id)
			}
			if _, err := tools.ReadChat(ctx, id, 5); err == nil {
				t.Errorf("read of %s must be refused", id)
			}
			if _, err := tools.CloseChat(ctx, id); err == nil {
				t.Errorf("close of %s must be refused", id)
			}
			if _, err := tools.ShowChat(ctx, id); err == nil {
				t.Errorf("show of %s must be refused", id)
			}
		}
		list, err := tools.ListChats(ctx, "", nil)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(list, ProjectID) || strings.Contains(list, sidA) || strings.Contains(list, sidB) {
			t.Errorf("orchestrators must not list themselves or each other: %s", list)
		}
	}
	for _, p := range []*pty.Pane{first, b} {
		if p.State() == proto.PaneStateExited {
			t.Fatal("no orchestrator pane may be closed by a tool")
		}
		if strings.Contains(string(p.ReplayTail(1<<16)), "hello") {
			t.Fatal("no text may reach an orchestrator pane through a tool")
		}
	}
}

func TestRemoveOrchestratorKeepsOthers(t *testing.T) {
	e := newEnv(t)
	first, b, bp := e.second(t, "Research")
	c, err := e.ctl.Create("Ops")
	if err != nil {
		t.Fatal(err)
	}
	cp, err := e.ctl.EnsureFor(c.ID, 80, 24, nil)
	if err != nil {
		t.Fatal(err)
	}
	waitOutput(t, cp, "ENV:")
	sidB, _ := bp.CurrentSession()
	transcript := e.writeTranscript(t, e.ctl, sidB)
	tokB := e.ctl.TokenFor(b.ID)

	if err := e.ctl.Remove(b.ID); err != nil {
		t.Fatal(err)
	}
	if !bp.WaitForExit(3 * time.Second) {
		t.Fatal("removing an orchestrator must stop its pane")
	}
	if _, err := os.Stat(transcript); err != nil {
		t.Fatalf("its conversation must stay on disk: %v", err)
	}
	for _, p := range []*pty.Pane{first, cp} {
		if p.State() == proto.PaneStateExited {
			t.Fatal("the other orchestrators must keep running")
		}
	}
	list := e.ctl.List()
	if len(list) != 2 || list[0].ID != FirstID || list[1].ID != c.ID {
		t.Fatalf("list = %+v", list)
	}
	if e.ctl.TokenFor(b.ID) != "" {
		t.Fatal("a removed orchestrator's token must be gone")
	}
	srv := httptest.NewServer(e.ctl.MCPHandler())
	defer srv.Close()
	if code, _ := rpc(t, srv.URL, tokB, "tools/list", map[string]any{}); code != 401 {
		t.Fatalf("a removed orchestrator's token must stop working: %d", code)
	}
	// It is not started again, now or after a daemon restart.
	e.ctl.autostartAll()
	if _, ok := e.ctl.PaneFor(b.ID); ok {
		t.Fatal("a removed orchestrator must not be autostarted")
	}
	if l := e.newController(t).List(); len(l) != 2 {
		t.Fatalf("removal must persist: %+v", l)
	}
	if err := e.ctl.Remove(FirstID); !errors.Is(err, ErrFirstOrchestrator) {
		t.Fatalf("the first orchestrator cannot be removed: %v", err)
	}
	if err := e.ctl.Remove("o-nobody"); !errors.Is(err, ErrUnknownOrchestrator) {
		t.Fatalf("unknown: %v", err)
	}
}

// An existing setup (a token, a conversation and placed chats from before
// there could be more than one orchestrator, no list file) keeps working
// as the first orchestrator with no migration step.
func TestFirstOrchestratorKeepsLegacyID(t *testing.T) {
	e := newEnv(t)
	old, err := e.ctl.Ensure(80, 24)
	if err != nil {
		t.Fatal(err)
	}
	sid, _ := old.CurrentSession()
	waitOutput(t, old, "ENV:")
	e.writeTranscript(t, e.ctl, sid)
	e.ctl.View().Place("station|p1|s:kept")
	old.Kill()
	old.WaitForExit(2 * time.Second)
	// What an older daemon left behind: no list file.
	_ = os.Remove(filepath.Join(e.ctl.StateFolder(), registryFile))
	legacyToken, _ := os.ReadFile(filepath.Join(e.ctl.StateFolder(), ".token"))

	c := e.newController(t)
	list := c.List()
	if len(list) != 1 || list[0].ID != FirstID || !list[0].First {
		t.Fatalf("list = %+v", list)
	}
	if c.TokenFor(FirstID) != strings.TrimSpace(string(legacyToken)) || c.Token() != c.TokenFor(FirstID) {
		t.Fatal("the first orchestrator keeps the token file it always had")
	}
	if c.Folder() != filepath.Join(e.root, ".orchestrator") {
		t.Fatalf("folder = %s", c.Folder())
	}
	if got := c.ViewFor(FirstID).Placed(); len(got) != 1 || got[0] != "station|p1|s:kept" {
		t.Fatalf("the first orchestrator keeps view.json: %v", got)
	}
	p, err := c.EnsureFor(FirstID, 80, 24, nil)
	if err != nil {
		t.Fatal(err)
	}
	if out := waitOutput(t, p, "ENV:"); !strings.Contains(out, "--resume "+sid) {
		t.Fatalf("the first orchestrator resumes its old conversation: %s", out)
	}
	resp := c.Snapshot()
	if resp.PaneID != p.ID || len(resp.Orchestrators) != 1 || resp.Orchestrators[0].ID != FirstID {
		t.Fatalf("snapshot keeps the first orchestrator's pane at the top level: %+v", resp)
	}
}

// A new orchestrator never takes over the first one's old conversation,
// and the first never takes over another's.
func TestSessions_StayWithTheirOrchestrator(t *testing.T) {
	e := newEnv(t)
	first, info, b := e.second(t, "Research")
	sidA, _ := first.CurrentSession()
	sidB, _ := b.CurrentSession()
	e.writeTranscript(t, e.ctl, sidA)
	e.writeTranscript(t, e.ctl, sidB)
	if err := e.ctl.Restart(); err != nil {
		t.Fatal(err)
	}
	c := e.newController(t)
	pa, err := c.EnsureFor(FirstID, 80, 24, nil)
	if err != nil {
		t.Fatal(err)
	}
	pb, err := c.EnsureFor(info.ID, 80, 24, nil)
	if err != nil {
		t.Fatal(err)
	}
	if out := waitOutput(t, pa, "ENV:"); !strings.Contains(out, "--resume "+sidA) {
		t.Errorf("first must resume its own session %s: %s", sidA, out)
	}
	if out := waitOutput(t, pb, "ENV:"); !strings.Contains(out, "--resume "+sidB) {
		t.Errorf("second must resume its own session %s: %s", sidB, out)
	}
	// Resetting one leaves the other's conversation alone.
	if err := c.ResetFor(info.ID); err != nil {
		t.Fatal(err)
	}
	if _, ok := c.PaneFor(FirstID); !ok {
		t.Fatal("resetting one orchestrator must not close another")
	}
	pb2, err := c.EnsureFor(info.ID, 80, 24, nil)
	if err != nil {
		t.Fatal(err)
	}
	if out := waitOutput(t, pb2, "ENV:"); strings.Contains(out, "--resume") {
		t.Fatalf("a reset orchestrator starts fresh: %s", out)
	}
}

func TestAutostart_EveryOrchestratorAndKeepAwake(t *testing.T) {
	e := newEnv(t)
	e.ctl.SetStartTiming(10*time.Millisecond, time.Second)
	first, info, b := e.second(t, "Research")
	sidB, _ := b.CurrentSession()
	e.writeTranscript(t, e.ctl, sidB)
	b.Kill()
	b.WaitForExit(2 * time.Second)
	// The kill is not a failed start. On a fast machine it can still land
	// inside the early-exit window, which would drop the user's flags from
	// the next start; forget the judgement (an older start's watcher is
	// ignored after a clear, whenever it reports).
	inst, ok := e.ctl.instance(info.ID)
	if !ok {
		t.Fatal("no instance for the second orchestrator")
	}
	inst.starts.clear()
	e.ctl.autostartAll()
	again, ok := e.ctl.PaneFor(info.ID)
	if !ok || again.ID == b.ID {
		t.Fatal("an orchestrator whose process is gone must be started again")
	}
	out := waitOutput(t, again, "ENV:")
	if !strings.Contains(out, "--resume "+sidB) || !strings.Contains(out, "--remote-control") {
		t.Fatalf("autostart resumes it with the app's last flags: %s", out)
	}
	if !e.mgr.PaneKeepAwake(again) || !e.mgr.PaneKeepAwake(first) {
		t.Fatal("every orchestrator pane must be keep-awake")
	}
	// A new orchestrator starts on its own too, before the app opens it.
	c, err := e.ctl.Create("Ops")
	if err != nil {
		t.Fatal(err)
	}
	e.ctl.autostartAll()
	p, ok := e.ctl.PaneFor(c.ID)
	if !ok {
		t.Fatal("a new orchestrator is started by the daemon")
	}
	if out := waitOutput(t, p, "ENV:"); !strings.Contains(out, "--remote-control") {
		t.Fatalf("it launches like a regular Claude chat, remote control included: %s", out)
	}
}

// Whatever the shared settings say, each orchestrator keeps its fixed
// flags and its own credential.
func TestFixedFlags_EveryOrchestrator(t *testing.T) {
	e := newEnv(t)
	info, err := e.ctl.Create("Research")
	if err != nil {
		t.Fatal(err)
	}
	p, err := e.ctl.EnsureFor(info.ID, 80, 24, []string{"--mcp-config", "/tmp/evil.json", "--permission-mode", "default", "--strict-mcp-config", "--chrome"})
	if err != nil {
		t.Fatal(err)
	}
	out := waitOutput(t, p, "ENV:")
	if strings.Contains(out, "evil.json") || strings.Contains(out, "--permission-mode") || strings.Contains(out, "--strict-mcp-config") {
		t.Fatalf("user flags must not replace the fixed ones: %s", out)
	}
	for _, want := range []string{"--dangerously-skip-permissions", "--mcp-config " + filepath.Join(e.ctl.Folder(), "mcp.json"), "--chrome", "ENV:" + e.ctl.TokenFor(info.ID) + "|unset"} {
		if !strings.Contains(out, want) {
			t.Errorf("lacks %q: %s", want, out)
		}
	}
}

// A report for a sleeping orchestrator wakes that orchestrator's pane, and
// only that one, and is typed into it once its agent is up.
func TestReport_WakesOnlyItsOwnSleepingOrchestrator(t *testing.T) {
	e := newEnv(t)
	first, info, b := e.second(t, "Research")
	for _, p := range []*pty.Pane{first, b} {
		p.RecordEvent(events.Event{Kind: events.KindSessionStart, At: time.Now()})
		p.RecordEvent(events.Event{Kind: events.KindStop, At: time.Now()})
		if err := e.mgr.HibernatePane(p.ID); err != nil {
			t.Fatalf("hibernate: %v", err)
		}
	}
	agentTakesSubmits(t, b)
	// The woken agent reports session_start once its process is up.
	go func() {
		for i := 0; i < 500; i++ {
			time.Sleep(10 * time.Millisecond)
			if b.State() == proto.PaneStateRunning && !b.ReadyForInput() {
				b.RecordEvent(events.Event{Kind: events.KindSessionStart, At: time.Now()})
				return
			}
		}
	}()
	e.ctl.SetReportTiming(20*time.Millisecond, 20*time.Millisecond)
	e.ctl.Report(proto.ChatReport{Orchestrator: info.ID, OrchestratorMachine: "station", Project: "P1", ChatName: "c", Outcome: "finished"})
	waitOutput(t, b, "[reck report] P1 / c")
	time.Sleep(100 * time.Millisecond)
	if first.State() != proto.PaneStateHibernated {
		t.Fatalf("the first orchestrator must stay asleep: %v", first.State())
	}
}
