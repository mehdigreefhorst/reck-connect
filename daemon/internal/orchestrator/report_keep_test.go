package orchestrator

import (
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/rudie-verweij/reck-connect/proto"
)

// Reports are checked again when they are typed, not only when they
// arrive: settings changed while a batch was held apply to it.
func TestReporter_KeepCheckedAtDelivery(t *testing.T) {
	e := newRepEnv()
	allow := true
	e.rep.cfg.Keep = func(rep proto.ChatReport) bool { return allow || rep.Seq == 2 }
	e.target.agent = proto.AgentStateWorking
	e.rep.Add(report(1))
	e.rep.Add(report(2))
	e.clock.advance(30 * time.Second)
	allow = false // the user narrows it while the batch waits
	e.target.agent = proto.AgentStateIdle
	e.clock.advance(HoldRecheck)
	if len(e.target.delivered) != 2 {
		t.Fatalf("delivered = %q", e.target.delivered)
	}
	if strings.Contains(e.target.delivered[0], "chat1") || !strings.Contains(e.target.delivered[0], "chat2") {
		t.Fatalf("only the still-allowed report: %q", e.target.delivered[0])
	}
}

// Nothing left to type: nothing is typed, and the reporter is ready for
// the next report.
func TestReporter_AllDroppedAtDeliveryTypesNothing(t *testing.T) {
	e := newRepEnv()
	allow := false
	e.rep.cfg.Keep = func(proto.ChatReport) bool { return allow }
	e.rep.Add(report(1))
	e.clock.advance(time.Minute)
	if len(e.target.delivered) != 0 {
		t.Fatalf("nothing allowed, nothing typed: %q", e.target.delivered)
	}
	allow = true
	e.rep.Add(report(2))
	e.clock.advance(time.Minute)
	if len(e.target.delivered) != 2 || !strings.Contains(e.target.delivered[0], "chat2") {
		t.Fatalf("the next report goes through: %q", e.target.delivered)
	}
}

// The controller keeps a report only while its orchestrator wants
// reports and may use the chat's project.
func TestController_ReportKeptOnlyWhileAllowed(t *testing.T) {
	e := newEnv(t)
	info, err := e.ctl.Create("Ops")
	if err != nil {
		t.Fatal(err)
	}
	rep := proto.ChatReport{ChatID: "station|p1|s:1", Orchestrator: info.ID, OrchestratorMachine: "station"}
	if !e.ctl.keepReport(info.ID, rep) {
		t.Fatal("defaults keep every report")
	}
	p := onlyProjects(proto.OrchestratorProject{Machine: MachineStation, ProjectID: "other"})
	if err := e.ctl.SetPermissions(info.ID, p); err != nil {
		t.Fatal(err)
	}
	if e.ctl.keepReport(info.ID, rep) {
		t.Fatal("a chat in a project it may not use is not reported")
	}
	if !e.ctl.keepReport(info.ID, proto.ChatReport{ChatID: "station|other|s:1"}) {
		t.Fatal("an allowed project is reported")
	}
	if e.ctl.keepReport(info.ID, proto.ChatReport{ChatID: "garbage"}) {
		t.Fatal("an unreadable chat id is not reported under a list")
	}
	p.Reports = false
	if err := e.ctl.SetPermissions(info.ID, p); err != nil {
		t.Fatal(err)
	}
	if e.ctl.keepReport(info.ID, proto.ChatReport{ChatID: "station|other|s:1"}) {
		t.Fatal("reports off: nothing is reported")
	}
}

// A closed orchestrator's token opens nothing until it is reopened.
func TestMCP_ClosedOrchestratorTokenRefused(t *testing.T) {
	e := newEnv(t)
	info, err := e.ctl.Create("Ops")
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(e.ctl.MCPHandler())
	defer srv.Close()
	token := e.ctl.TokenFor(info.ID)
	if code, _ := rpc(t, srv.URL, token, "tools/list", map[string]any{}); code != 200 {
		t.Fatalf("open: %d", code)
	}
	if err := e.ctl.Close(info.ID); err != nil {
		t.Fatal(err)
	}
	if code, _ := rpc(t, srv.URL, token, "tools/list", map[string]any{}); code != 401 {
		t.Fatalf("closed: want 401, got %d", code)
	}
	if code, _ := rpc(t, srv.URL, e.ctl.Token(), "tools/list", map[string]any{}); code != 200 {
		t.Fatalf("the first is unaffected: %d", code)
	}
	if err := e.ctl.Reopen(info.ID); err != nil {
		t.Fatal(err)
	}
	if code, _ := rpc(t, srv.URL, token, "tools/list", map[string]any{}); code != 200 {
		t.Fatalf("reopened: %d", code)
	}
}
