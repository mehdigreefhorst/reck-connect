package summaries

import (
	"testing"
	"time"

	"github.com/rudie-verweij/reck-connect/daemon/internal/pty"
)

var orchO2 = pty.Sender{ID: "o2", Machine: "station"}

// #363: a report goes to the orchestrator the chat is attached to when it
// is sent. o1 started the turn; o2 attached the chat meanwhile.
func TestReport_GoesToTheChatsCurrentOrchestrator(t *testing.T) {
	e := newSchedEnv(t)
	e.orchTurn("c")
	e.update("c", func(v *PaneView) { v.LastOrchestrator, v.LastOrchAt = orchO1, schedBase })
	e.work("c", schedBase, true)
	e.sched.TurnEnded(e.get("c"), "finished")
	e.update("c", func(v *PaneView) { v.LastOrchestrator, v.LastOrchAt = orchO2, schedBase.Add(10*time.Second) })
	e.tickAt(schedBase.Add(61 * time.Second))
	r := e.reportList()
	if len(r) != 1 || r[0].Orchestrator != "o2" {
		t.Fatalf("one report to o2, got %+v", r)
	}
}

// The same for a report owed when the chat moved on.
func TestReport_AnOwedReportGoesToTheCurrentOrchestrator(t *testing.T) {
	e := newSchedEnv(t)
	e.orchTurn("c")
	e.update("c", func(v *PaneView) { v.LastOrchestrator, v.LastOrchAt = orchO1, schedBase })
	e.reply("c", schedBase.Add(5*time.Second), "done with o1's task")
	e.sched.TurnEnded(e.get("c"), "finished")
	e.update("c", func(v *PaneView) {
		v.LastOrchestrator, v.LastOrchAt = orchO2, schedBase.Add(10*time.Second)
		v.Orchestrator, v.OriginAt = orchO2, schedBase.Add(10*time.Second)
	})
	e.tickAt(schedBase.Add(20 * time.Second))
	r := e.reportList()
	if len(r) != 1 || r[0].Orchestrator != "o2" {
		t.Fatalf("the owed report to o2, got %+v", r)
	}
}

// o2 attached the chat while o1's report waited, and the chat then
// closed: the owed report still goes to o2.
func TestReport_AnAttachSeenBeforeTheChatClosesHolds(t *testing.T) {
	e := newSchedEnv(t)
	e.orchTurn("c")
	e.update("c", func(v *PaneView) { v.LastOrchestrator, v.LastOrchAt = orchO1, schedBase })
	e.reply("c", schedBase.Add(5*time.Second), "done")
	e.work("c", schedBase.Add(5*time.Second), true)
	e.sched.TurnEnded(e.get("c"), "finished")
	e.update("c", func(v *PaneView) { v.LastOrchestrator, v.LastOrchAt = orchO2, schedBase.Add(10*time.Second) })
	e.tickAt(schedBase.Add(20 * time.Second)) // within the quiet minute
	e.close("c")
	e.tickAt(schedBase.Add(30 * time.Second))
	r := e.reportList()
	if len(r) != 1 || r[0].Orchestrator != "o2" {
		t.Fatalf("the owed report to o2, got %+v", r)
	}
}

// close takes the chat's view away: it is no longer open.
func (e *schedEnv) close(name string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	for i := range e.views {
		if e.views[i].SessionID == name {
			e.views = append(e.views[:i], e.views[i+1:]...)
			return
		}
	}
}
