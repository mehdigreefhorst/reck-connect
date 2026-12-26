package summaries

import (
	"strings"
	"testing"
	"time"

	"github.com/rudie-verweij/reck-connect/daemon/internal/pty"
)

var orchO1 = pty.Sender{ID: "o1", Machine: "station"}

// orchChat is a chat orchestrator o1 worked in at schedBase.
func (e *schedEnv) orchChat(name string) {
	v := e.view(name, pty.OriginUser)
	v.LastOrchestrator, v.LastOrchAt = orchO1, schedBase
}

// noticeTurn writes a reply at `at` and ends a turn no submit started
// (an inbox notice's): the kind that is handed back. The user's own
// turns are not (#363).
func (e *schedEnv) noticeTurn(name string, at time.Time, text string) {
	e.reply(name, at, text)
	e.update(name, func(v *PaneView) { v.Origin, v.OriginAt = pty.OriginNone, at })
	e.sched.TurnEnded(e.get(name), "finished")
}

func (e *schedEnv) handbacks() []string {
	var out []string
	for _, r := range e.reportList() {
		if r.Outcome == HandedBack {
			out = append(out, r.Orchestrator+": "+r.Summary)
		}
	}
	return out
}

func TestHandBack_AfterTwoQuietMinutes(t *testing.T) {
	e := newSchedEnv(t)
	e.orchChat("c")
	at := schedBase.Add(time.Minute)
	e.noticeTurn("c", at, "Mehdi chose option B")
	e.tickAt(at.Add(2*time.Minute - time.Second))
	if got := e.handbacks(); len(got) != 0 {
		t.Fatalf("before two minutes: %v", got)
	}
	e.tickAt(at.Add(2*time.Minute + time.Second))
	got := e.handbacks()
	if len(got) != 1 || !strings.HasPrefix(got[0], "o1: ") || !strings.Contains(got[0], "Mehdi chose option B") {
		t.Fatalf("one hand-back to o1 with the reply: %v", got)
	}
	e.tickAt(at.Add(20 * time.Minute))
	if got := e.handbacks(); len(got) != 1 {
		t.Fatalf("nothing new at 5 and 15 minutes: nothing more is sent: %v", got)
	}
}

func TestHandBack_TypingAndWorkingHoldIt(t *testing.T) {
	e := newSchedEnv(t)
	e.orchChat("c")
	e.noticeTurn("c", schedBase, "done")
	due := schedBase.Add(2*time.Minute + time.Second)
	e.update("c", func(v *PaneView) { v.TypingAt = due.Add(-10 * time.Second) })
	e.tickAt(due)
	if got := e.handbacks(); len(got) != 0 {
		t.Fatalf("held while he types: %v", got)
	}
	e.update("c", func(v *PaneView) { v.TypingAt = time.Time{}; v.Activity.Working = true })
	e.tickAt(due.Add(time.Second))
	if got := e.handbacks(); len(got) != 0 {
		t.Fatalf("held while the chat works: %v", got)
	}
	e.update("c", func(v *PaneView) { v.Activity.Working = false })
	e.tickAt(due.Add(2 * time.Second))
	if got := e.handbacks(); len(got) != 1 {
		t.Fatalf("sent once both stop: %v", got)
	}
}

func TestHandBack_SomethingNewIsSentAtTheNextCheck(t *testing.T) {
	e := newSchedEnv(t)
	e.orchChat("c")
	e.noticeTurn("c", schedBase, "first")
	e.tickAt(schedBase.Add(2*time.Minute + time.Second))
	// A reply with no turn end of its own (a background task's output).
	e.reply("c", schedBase.Add(3*time.Minute), "second")
	e.tickAt(schedBase.Add(5*time.Minute + time.Second))
	got := e.handbacks()
	if len(got) != 2 || !strings.Contains(got[1], "second") {
		t.Fatalf("the new reply at the 5-minute check: %v", got)
	}
	e.tickAt(schedBase.Add(15*time.Minute + time.Second))
	e.tickAt(schedBase.Add(40 * time.Minute))
	if got := e.handbacks(); len(got) != 2 {
		t.Fatalf("no more after 15 minutes: %v", got)
	}
}

func TestHandBack_AnOrchestratorTurnCancelsIt(t *testing.T) {
	e := newSchedEnv(t)
	e.orchChat("c")
	e.noticeTurn("c", schedBase, "done")
	e.update("c", func(v *PaneView) { v.LastOrchAt = schedBase.Add(time.Minute) })
	e.tickAt(schedBase.Add(3 * time.Minute))
	e.tickAt(schedBase.Add(20 * time.Minute))
	if got := e.handbacks(); len(got) != 0 {
		t.Fatalf("the orchestrator came back: no hand-back: %v", got)
	}
}

func TestHandBack_OnlyWhereAnOrchestratorWorkedRecently(t *testing.T) {
	e := newSchedEnv(t)
	e.view("mine", pty.OriginUser)
	e.orchChat("old")
	e.update("old", func(v *PaneView) { v.LastOrchAt = schedBase.Add(-13 * time.Hour) })
	e.noticeTurn("mine", schedBase, "x")
	e.noticeTurn("old", schedBase, "x")
	e.tickAt(schedBase.Add(3 * time.Minute))
	if got := e.handbacks(); len(got) != 0 {
		t.Fatalf("no orchestrator, or one 13 hours ago: %v", got)
	}
}

func TestHandBack_ALaterTurnMovesTheAnchor(t *testing.T) {
	e := newSchedEnv(t)
	e.orchChat("c")
	e.noticeTurn("c", schedBase, "one")
	e.noticeTurn("c", schedBase.Add(90*time.Second), "two")
	e.tickAt(schedBase.Add(2*time.Minute + time.Second))
	if got := e.handbacks(); len(got) != 0 {
		t.Fatalf("counted from the latest turn: %v", got)
	}
	e.tickAt(schedBase.Add(90*time.Second + 2*time.Minute + time.Second))
	if got := e.handbacks(); len(got) != 1 || !strings.Contains(got[0], "two") {
		t.Fatalf("%v", got)
	}
}

func TestHandBack_ASleepingOrClosedChatDropsIt(t *testing.T) {
	e := newSchedEnv(t)
	e.orchChat("c")
	e.noticeTurn("c", schedBase, "done")
	e.update("c", func(v *PaneView) { v.Asleep = true })
	e.tickAt(schedBase.Add(3 * time.Minute))
	e.update("c", func(v *PaneView) { v.Asleep = false })
	e.tickAt(schedBase.Add(6 * time.Minute))
	if got := e.handbacks(); len(got) != 0 {
		t.Fatalf("dropped when the chat slept: %v", got)
	}
}

// The orchestrator's own turn is reported; the user's turn after it is
// handed back, and the report's reply is not repeated.
func TestHandBack_AfterAReportOnlyWhatIsNew(t *testing.T) {
	e := newSchedEnv(t)
	e.view("c", pty.OriginOrchestrator)
	e.update("c", func(v *PaneView) { v.Orchestrator, v.LastOrchestrator, v.LastOrchAt = orchO1, orchO1, schedBase })
	e.reply("c", schedBase.Add(10*time.Second), "orchestrator's answer")
	e.sched.TurnEnded(e.get("c"), "finished")
	e.noticeTurn("c", schedBase.Add(30*time.Second), "Mehdi's follow-up")
	e.tickAt(schedBase.Add(31 * time.Second))
	reps := e.reportList()
	if len(reps) != 1 || reps[0].Outcome != "finished" || !strings.Contains(reps[0].Summary, "orchestrator's answer") {
		t.Fatalf("the owed report first: %+v", reps)
	}
	e.tickAt(schedBase.Add(30*time.Second + 2*time.Minute + time.Second))
	if got := e.handbacks(); len(got) != 1 || !strings.Contains(got[0], "Mehdi's follow-up") {
		t.Fatalf("then the hand-back: %v", got)
	}
}

// A turn nobody started (a notice's, a task's) ending right after an
// orchestrator turn does not hurry its report past the quiet minute.
func TestTurnEnded_ANobodysTurnLeavesTheOwedReportWaiting(t *testing.T) {
	e := newSchedEnv(t)
	e.view("c", pty.OriginOrchestrator)
	e.work("c", schedBase, false)
	e.sched.TurnEnded(e.get("c"), "finished")
	// The pane's last submitted turn is still the orchestrator's; only the
	// ended turn is nobody's.
	nobodys := e.get("c")
	nobodys.Origin = pty.OriginNone
	e.sched.TurnEnded(nobodys, "finished")
	e.tickAt(schedBase.Add(5 * time.Second))
	if r := e.reportList(); len(r) != 0 {
		t.Fatalf("reported before the quiet minute: %+v", r)
	}
}

func TestHandBack_NotAfterTheTwelveHourWindow(t *testing.T) {
	e := newSchedEnv(t)
	e.orchChat("c")
	e.update("c", func(v *PaneView) { v.LastOrchAt = schedBase.Add(-12*time.Hour + time.Minute) })
	e.noticeTurn("c", schedBase, "x")
	e.tickAt(schedBase.Add(3 * time.Minute))
	if got := e.handbacks(); len(got) != 0 {
		t.Fatalf("the window closed before the check: %v", got)
	}
}
