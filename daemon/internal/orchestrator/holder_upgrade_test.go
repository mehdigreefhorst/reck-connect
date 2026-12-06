package orchestrator

import (
	"testing"
	"time"

	"github.com/rudie-verweij/reck-connect/daemon/internal/events"
	"github.com/rudie-verweij/reck-connect/daemon/internal/pty"
	"github.com/rudie-verweij/reck-connect/proto"
)

// Phase 10: the daemon leaves an orchestrator on its holder build while it
// has work in flight.
func TestHolderUpgradeBusy(t *testing.T) {
	e := newEnv(t)
	first, info, second := e.second(t, "Research")
	chat, _ := e.chatPane(t)

	if why := e.ctl.HolderUpgradeBusy(chat); why != "" {
		t.Fatalf("a regular chat: %q, want no veto", why)
	}
	if why := e.ctl.HolderUpgradeBusy(first); why != "" {
		t.Fatalf("idle orchestrator: %q, want no veto", why)
	}

	// A turn the second orchestrator started is still running.
	chat.MarkOrchestratorTurn(time.Now(), pty.Sender{ID: info.ID, Machine: "station"})
	chat.RecordEvent(events.Event{Kind: events.KindUserPrompt, At: time.Now()})
	if chat.AgentState() != proto.AgentStateWorking {
		t.Fatalf("chat state %s", chat.AgentState())
	}
	if why := e.ctl.HolderUpgradeBusy(second); why == "" {
		t.Fatal("orchestrator with a delegated turn running: want a veto")
	}
	if why := e.ctl.HolderUpgradeBusy(first); why != "" {
		t.Fatalf("the other orchestrator is not busy: %q", why)
	}
	chat.RecordEvent(events.Event{Kind: events.KindStop, At: time.Now()})
	if why := e.ctl.HolderUpgradeBusy(second); why != "" {
		t.Fatalf("turn ended: %q, want no veto", why)
	}

	// Reports waiting to be typed into it.
	e.ctl.SetReportTiming(time.Hour, time.Hour)
	inst, _ := e.ctl.instance(FirstID)
	inst.reporter.Add(proto.ChatReport{Orchestrator: FirstID})
	if why := e.ctl.HolderUpgradeBusy(first); why == "" {
		t.Fatal("orchestrator with reports waiting: want a veto")
	}
}
