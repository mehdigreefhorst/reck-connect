package summaries

import (
	"testing"
	"time"

	"github.com/rudie-verweij/reck-connect/daemon/internal/pty"
)

// #341: a turn that already sent its orchestrator a request
// (tell_orchestrator) is not reported again; the request is its summary.

// orchTurn is a turn orchestrator o1 started in chat name at schedBase.
func (e *schedEnv) orchTurn(name string) {
	v := e.view(name, pty.OriginOrchestrator)
	v.Orchestrator = orchO1
}

func TestRequest_TurnWithARequestIsNotReported(t *testing.T) {
	e := newSchedEnv(t)
	e.orchTurn("c")
	e.sched.Requested(e.get("c"), orchO1, "Filed #339; proposed fix")
	e.work("c", schedBase.Add(10*time.Second), true)
	e.sched.TurnEnded(e.get("c"), "finished")
	e.tickAt(schedBase.Add(2 * time.Minute))
	e.tickAt(schedBase.Add(20 * time.Minute))
	if r := e.reportList(); len(r) != 0 {
		t.Fatalf("the request was the report: %+v", r)
	}
	if n := e.runner.count(); n != 0 {
		t.Fatalf("no summary fork for it, got %d", n)
	}
	latest, ok := e.store.Latest("p1", "c")
	if !ok || latest.Trigger != "request" || latest.Kind != "request" || latest.Text != "Filed #339; proposed fix" {
		t.Fatalf("the request is the latest summary: %+v %v", latest, ok)
	}
}

func TestRequest_TheLastRequestOfATurnIsItsSummary(t *testing.T) {
	e := newSchedEnv(t)
	e.orchTurn("c")
	e.sched.Requested(e.get("c"), orchO1, "first")
	e.clock.set(schedBase.Add(5 * time.Second))
	e.sched.Requested(e.get("c"), orchO1, "second")
	if latest, _ := e.store.Latest("p1", "c"); latest.Text != "second" {
		t.Fatalf("latest = %+v", latest)
	}
}

func TestRequest_AFailedTurnIsStillReported(t *testing.T) {
	e := newSchedEnv(t)
	e.orchTurn("c")
	e.sched.Requested(e.get("c"), orchO1, "working on it")
	e.work("c", schedBase.Add(10*time.Second), false)
	e.sched.TurnEnded(e.get("c"), "failed")
	e.tickAt(schedBase.Add(2 * time.Minute))
	if r := e.reportList(); len(r) != 1 || r[0].Outcome != "failed" {
		t.Fatalf("a failure is news: %+v", r)
	}
}

func TestRequest_ToAnotherOrchestratorDoesNotCancelTheReport(t *testing.T) {
	e := newSchedEnv(t)
	e.orchTurn("c")
	e.sched.Requested(e.get("c"), pty.Sender{ID: "o2", Machine: "station"}, "for o2")
	e.work("c", schedBase.Add(10*time.Second), false)
	e.sched.TurnEnded(e.get("c"), "finished")
	e.tickAt(schedBase.Add(2 * time.Minute))
	if r := e.reportList(); len(r) != 1 || r[0].Orchestrator != "o1" {
		t.Fatalf("o1 still gets its report: %+v", r)
	}
}

func TestRequest_FromAnEarlierTurnDoesNotCancelTheReport(t *testing.T) {
	e := newSchedEnv(t)
	e.orchTurn("c")
	e.sched.Requested(e.get("c"), orchO1, "old turn")
	next := schedBase.Add(time.Minute)
	e.update("c", func(v *PaneView) { v.OriginAt = next })
	e.work("c", next.Add(10*time.Second), false)
	e.sched.TurnEnded(e.get("c"), "finished")
	e.tickAt(next.Add(2 * time.Minute))
	if r := e.reportList(); len(r) != 1 {
		t.Fatalf("a newer turn without a request is reported: %+v", r)
	}
}

func TestRequest_ATurnMovedOnFromIsNotReported(t *testing.T) {
	e := newSchedEnv(t)
	e.orchTurn("c")
	e.sched.Requested(e.get("c"), orchO1, "done, see #340")
	e.work("c", schedBase.Add(10*time.Second), false)
	e.sched.TurnEnded(e.get("c"), "finished")
	// The user's turn follows at once: the owed report is due now.
	e.update("c", func(v *PaneView) { v.Origin, v.OriginAt = pty.OriginUser, schedBase.Add(20*time.Second) })
	e.sched.TurnEnded(e.get("c"), "finished")
	e.tickAt(schedBase.Add(30 * time.Second))
	for _, r := range e.reportList() {
		if r.Outcome != HandedBack {
			t.Fatalf("the owed report was the request: %+v", r)
		}
	}
}

func TestRequest_HandBackSkippedWhenTheChatToldItsOrchestrator(t *testing.T) {
	e := newSchedEnv(t)
	e.orchChat("c")
	at := schedBase.Add(time.Minute)
	// The user's turn starts, sends a request, then ends.
	e.update("c", func(v *PaneView) { v.Origin, v.OriginAt = pty.OriginUser, at.Add(-30*time.Second) })
	e.clock.set(at.Add(-10 * time.Second))
	e.sched.Requested(e.get("c"), orchO1, "Mehdi chose B; told you")
	e.reply("c", at, "Mehdi chose option B")
	e.sched.TurnEnded(e.get("c"), "finished")
	e.tickAt(at.Add(2*time.Minute + time.Second))
	if got := e.handbacks(); len(got) != 0 {
		t.Fatalf("the request was the hand-back: %v", got)
	}
	// A later turn without a request is handed back as usual.
	later := at.Add(4 * time.Minute)
	e.noticeTurn("c", later, "something new")
	e.tickAt(later.Add(2*time.Minute + time.Second))
	if got := e.handbacks(); len(got) != 1 {
		t.Fatalf("later turn handed back: %v", got)
	}
}

// Review of #342: a request from a later turn is not the report of an
// earlier one still owed.
func TestRequest_ALaterTurnsRequestDoesNotCancelAnOwedReport(t *testing.T) {
	e := newSchedEnv(t)
	e.orchTurn("c")
	e.work("c", schedBase.Add(10*time.Second), false)
	e.sched.TurnEnded(e.get("c"), "finished")
	// The user's turn starts before the report is due and sends a request.
	userAt := schedBase.Add(20 * time.Second)
	e.update("c", func(v *PaneView) { v.Origin, v.OriginAt = pty.OriginUser, userAt })
	e.clock.set(userAt.Add(5 * time.Second))
	e.sched.Requested(e.get("c"), orchO1, "a question of the user's turn")
	e.tickAt(schedBase.Add(2 * time.Minute))
	var reports int
	for _, r := range e.reportList() {
		if r.Outcome == "finished" {
			reports++
		}
	}
	if reports != 1 {
		t.Fatalf("the orchestrator's own turn is still reported: %+v", e.reportList())
	}
}
