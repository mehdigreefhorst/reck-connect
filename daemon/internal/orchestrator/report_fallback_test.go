package orchestrator

import (
	"strings"
	"testing"

	"github.com/rudie-verweij/reck-connect/proto"
)

// #363 (Mehdi, 26 Dec): a closed orchestrator's chats report to nobody
// until they are attached again; they no longer fall back to the first
// (#283). A deleted one's stay dropped too.
func TestRecipient_ClosedOrchestratorGetsNothing(t *testing.T) {
	e := newEnv(t)
	info, err := e.ctl.Create("Session")
	if err != nil {
		t.Fatal(err)
	}
	rep := func(id string) proto.ChatReport {
		return proto.ChatReport{ChatID: "station|p1|s:1", Orchestrator: id, OrchestratorMachine: e.ctl.cfg.Machine}
	}
	if got, ok := e.ctl.recipient(rep(info.ID)); !ok || got != info.ID {
		t.Fatalf("open: %q %v", got, ok)
	}
	if err := e.ctl.Close(info.ID); err != nil {
		t.Fatal(err)
	}
	if got, ok := e.ctl.recipient(rep(info.ID)); ok {
		t.Fatalf("closed: want nobody, got %q", got)
	}
	other := rep(info.ID)
	other.OrchestratorMachine = "local:12345678"
	if _, ok := e.ctl.recipient(other); ok {
		t.Fatal("another machine's orchestrator is still not ours")
	}
}

// #363: a chat attached to a closed orchestrator is told so, not that the
// orchestrator is on another machine; nothing goes to the first.
func TestRequest_ToAClosedOrchestratorSaysSo(t *testing.T) {
	e := newEnv(t)
	info, err := e.ctl.Create("Session")
	if err != nil {
		t.Fatal(err)
	}
	if err := e.ctl.Close(info.ID); err != nil {
		t.Fatal(err)
	}
	_, err = e.ctl.Request(proto.ChatReport{ChatID: "station|p1|s:1", Orchestrator: info.ID,
		OrchestratorMachine: e.ctl.cfg.Machine, Outcome: requestOutcome, Summary: "merge?"})
	if err == nil || !strings.Contains(err.Error(), "is closed") {
		t.Fatalf("want a closed error, got %v", err)
	}
}

// #363 round 2 (Mehdi, 26 Dec: "No one"): a chat no orchestrator is
// attached to works on its own; its reports and requests go to nobody,
// not to the first.
func TestRecipient_UnattachedChatGetsNobody(t *testing.T) {
	e := newEnv(t)
	rep := proto.ChatReport{ChatID: "station|p1|s:1", OrchestratorMachine: e.ctl.cfg.Machine}
	if got, ok := e.ctl.recipient(rep); ok {
		t.Fatalf("unattached: want nobody, got %q", got)
	}
	rep.Outcome, rep.Summary = requestOutcome, "merge?"
	_, err := e.ctl.Request(rep)
	if err == nil || !strings.Contains(err.Error(), "no orchestrator is attached") {
		t.Fatalf("want a not-attached error, got %v", err)
	}
}
