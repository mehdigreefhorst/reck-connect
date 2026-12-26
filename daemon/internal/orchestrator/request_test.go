package orchestrator

import (
	"strings"
	"testing"

	"github.com/rudie-verweij/reck-connect/proto"
)

// A chat's request (tell_orchestrator) goes straight into the
// orchestrator's inbox, and the chat hears what became of it.
func TestRequest_DeliveredOrWhyNot(t *testing.T) {
	e := newEnv(t)
	var posted []proto.ChatReport
	e.ctl.cfg.ReportInbox = func(chat string, rep proto.ChatReport) error {
		posted = append(posted, rep)
		return nil
	}
	rep := proto.ChatReport{ChatID: "station|p1|s:x", Project: "P1", ChatName: "fix", Outcome: "request", Summary: "merge #12", Orchestrator: FirstID, OrchestratorMachine: "station"}

	if _, err := e.ctl.Request(rep); err == nil || !strings.Contains(err.Error(), "not running") {
		t.Fatalf("an orchestrator that never ran: %v", err)
	}
	if _, err := e.ctl.Ensure(80, 24); err != nil {
		t.Fatal(err)
	}
	res, err := e.ctl.Request(rep)
	if err != nil || len(posted) != 1 || posted[0].Outcome != "request" || !strings.Contains(res, "delivered") {
		t.Fatalf("delivered: %q %v %+v", res, err, posted)
	}

	// Reports off does not mute requests: a request is not a report.
	p := DefaultPermissions()
	p.Reports = false
	if err := e.ctl.SetPermissions(FirstID, p); err != nil {
		t.Fatal(err)
	}
	if _, err := e.ctl.Request(rep); err != nil || len(posted) != 2 {
		t.Fatalf("reports off: %v %d", err, len(posted))
	}

	// A project the orchestrator may not see is refused.
	p.Projects.Mode = ScopeList
	if err := e.ctl.SetPermissions(FirstID, p); err != nil {
		t.Fatal(err)
	}
	if _, err := e.ctl.Request(rep); err == nil || len(posted) != 2 {
		t.Fatalf("outside its projects: %v %d", err, len(posted))
	}

	rep.Orchestrator = "nope"
	if _, err := e.ctl.Request(rep); err == nil {
		t.Fatal("an unknown orchestrator")
	}
}

func TestReport_ARelayedRequestFollowsRequestRules(t *testing.T) {
	e := newEnv(t)
	var posted int
	e.ctl.cfg.ReportInbox = func(string, proto.ChatReport) error { posted++; return nil }
	if _, err := e.ctl.Ensure(80, 24); err != nil {
		t.Fatal(err)
	}
	p := DefaultPermissions()
	p.Reports = false
	if err := e.ctl.SetPermissions(FirstID, p); err != nil {
		t.Fatal(err)
	}
	e.ctl.Report(proto.ChatReport{ChatID: "mac|p1|s:x", Outcome: "request", Summary: "help", Orchestrator: FirstID, OrchestratorMachine: "station"})
	e.ctl.Report(proto.ChatReport{ChatID: "mac|p1|s:x", Outcome: "finished", Orchestrator: FirstID, OrchestratorMachine: "station"})
	if posted != 1 {
		t.Fatalf("the request is delivered with reports off, the report is not: %d", posted)
	}
}

// A request for another machine's orchestrator is not this daemon's: the
// local subscriber ignores it quietly.
func TestReport_ARequestForAnotherMachineIsIgnored(t *testing.T) {
	e := newEnv(t)
	var posted int
	e.ctl.cfg.ReportInbox = func(string, proto.ChatReport) error { posted++; return nil }
	if _, err := e.ctl.Ensure(80, 24); err != nil {
		t.Fatal(err)
	}
	e.ctl.Report(proto.ChatReport{ChatID: "station|p1|s:x", Outcome: "request", OrchestratorMachine: "mac"})
	if posted != 0 {
		t.Fatal("not for an orchestrator here")
	}
}
