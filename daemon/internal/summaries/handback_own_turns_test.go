package summaries

import (
	"testing"
	"time"

	"github.com/rudie-verweij/reck-connect/daemon/internal/pty"
)

// #363 (Mehdi, 26 Dec): the user's own turns report to nobody. A turn no
// submit started (an inbox notice's) is still handed back.
func TestHandBack_TheUsersOwnTurnIsNotHandedBack(t *testing.T) {
	e := newSchedEnv(t)
	e.orchChat("c")
	at := schedBase.Add(time.Minute)
	e.reply("c", at, "Mehdi chose option B")
	e.update("c", func(v *PaneView) { v.Origin, v.OriginAt = pty.OriginUser, at })
	e.sched.TurnEnded(e.get("c"), "finished")
	e.tickAt(at.Add(20 * time.Minute))
	if got := e.handbacks(); len(got) != 0 {
		t.Fatalf("the user's own turn: no hand-back, got %v", got)
	}
}

func TestHandBack_ANoticeTurnIsStillHandedBack(t *testing.T) {
	e := newSchedEnv(t)
	e.orchChat("c")
	at := schedBase.Add(time.Minute)
	e.noticeTurn("c", at, "the build is green")
	e.tickAt(at.Add(2*time.Minute + time.Second))
	if got := e.handbacks(); len(got) != 1 {
		t.Fatalf("a notice's turn: one hand-back, got %v", got)
	}
}

// The user's prompt started work that ends in a later turn (a background
// task's notification): that is the user's work too, not handed back.
func TestHandBack_NotAfterTheUsersOwnPrompt(t *testing.T) {
	e := newSchedEnv(t)
	e.orchChat("c")
	e.update("c", func(v *PaneView) { v.LastSubmitByUser = true })
	at := schedBase.Add(time.Minute)
	e.noticeTurn("c", at, "the task you started finished")
	e.tickAt(at.Add(20 * time.Minute))
	if got := e.handbacks(); len(got) != 0 {
		t.Fatalf("after the user's own prompt: no hand-back, got %v", got)
	}
}

// The user prompts after a notice turn and stops it with Esc (no Stop):
// the pending hand-back must not carry the user's own work.
func TestHandBack_DroppedWhenTheUserPromptsAfterTheNotice(t *testing.T) {
	e := newSchedEnv(t)
	e.orchChat("c")
	at := schedBase.Add(time.Minute)
	e.noticeTurn("c", at, "the build is green")
	e.update("c", func(v *PaneView) { v.LastSubmitByUser = true })
	e.tickAt(at.Add(20 * time.Minute))
	if got := e.handbacks(); len(got) != 0 {
		t.Fatalf("after the user's own prompt: no hand-back, got %v", got)
	}
}
