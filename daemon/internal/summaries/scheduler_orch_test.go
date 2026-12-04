package summaries

import (
	"testing"
	"time"

	"github.com/rudie-verweij/reck-connect/daemon/internal/pty"
)

// A report names the orchestrator that started the turn, on every path:
// needs-you, a short turn's reply and a summarised turn.
func TestScheduler_ReportsNameTheStartingOrchestrator(t *testing.T) {
	e := newSchedEnv(t)
	e.view("n", pty.OriginOrchestrator).Orchestrator = pty.Sender{ID: "o-b", Machine: "station"}
	e.view("s", pty.OriginOrchestrator).Orchestrator = pty.Sender{ID: "o-c", Machine: "station"}
	e.view("w", pty.OriginOrchestrator).Orchestrator = pty.Sender{ID: "o-d", Machine: "local:0000000a"}
	e.sched.NeedsYou(e.get("n"), "Bash: ls")
	e.work("s", schedBase, false)
	e.work("w", schedBase, true)
	e.sched.TurnEnded(e.get("s"), "finished")
	e.sched.TurnEnded(e.get("w"), "finished")
	e.tickAt(schedBase.Add(61 * time.Second))
	got := map[string]string{}
	for _, r := range e.reportList() {
		got[r.ChatName] = r.OrchestratorMachine + "/" + r.Orchestrator
	}
	want := map[string]string{"n": "station/o-b", "s": "station/o-c", "w": "local:0000000a/o-d"}
	for name, orch := range want {
		if got[name] != orch {
			t.Errorf("report for %s went to %q, want %q (all: %v)", name, got[name], orch, got)
		}
	}
}
