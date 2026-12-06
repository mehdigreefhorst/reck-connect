package orchestrator

import (
	"errors"
	"testing"
	"time"
)

func hiddenIn(t *testing.T, c *Controller, id string) (list, view bool) {
	t.Helper()
	for _, i := range c.List() {
		if i.ID == id {
			list = i.Hidden
		}
	}
	for _, o := range c.Snapshot().Orchestrators {
		if o.ID == id {
			view = o.Hidden
		}
	}
	return list, view
}

// #283 round 2: Hide takes an orchestrator's tab away and keeps it running;
// the first can be hidden too, but never the last one visible.
func TestHide(t *testing.T) {
	e := newEnv(t)
	info, err := e.ctl.Create("Session")
	if err != nil {
		t.Fatal(err)
	}
	if err := e.ctl.SetHidden(FirstID, true); err != nil {
		t.Fatalf("the first can be hidden: %v", err)
	}
	if l, v := hiddenIn(t, e.ctl, FirstID); !l || !v {
		t.Fatalf("hidden in list %v, view %v", l, v)
	}
	if e.ctl.closed(FirstID) {
		t.Fatal("hiding is not closing")
	}
	if err := e.ctl.SetHidden(info.ID, true); !errors.Is(err, ErrLastVisible) {
		t.Fatalf("hiding the last visible one: want ErrLastVisible, got %v", err)
	}
	if err := e.ctl.SetHidden(FirstID, false); err != nil {
		t.Fatal(err)
	}
	if l, _ := hiddenIn(t, e.ctl, FirstID); l {
		t.Fatal("shown again")
	}
	if err := e.ctl.SetHidden("o-nobody", true); !errors.Is(err, ErrUnknownOrchestrator) {
		t.Fatalf("unknown: %v", err)
	}
}

func TestHide_ClosedIsNotVisibleAndReopenShows(t *testing.T) {
	e := newEnv(t)
	info, err := e.ctl.Create("Session")
	if err != nil {
		t.Fatal(err)
	}
	if err := e.ctl.SetHidden(info.ID, true); err != nil {
		t.Fatal(err)
	}
	if err := e.ctl.Close(info.ID); err != nil {
		t.Fatal(err)
	}
	if err := e.ctl.SetHidden(FirstID, true); !errors.Is(err, ErrLastVisible) {
		t.Fatalf("a closed one does not count as visible: %v", err)
	}
	if err := e.ctl.Reopen(info.ID); err != nil {
		t.Fatal(err)
	}
	if l, _ := hiddenIn(t, e.ctl, info.ID); l {
		t.Fatal("opening again shows it")
	}
	if got := e.ctl.Visible(); len(got) != 2 {
		t.Fatalf("visible = %v", got)
	}
}

// #283 round 2: the main orchestrator's inbox notices go to every visible
// orchestrator; while every one is hidden, main keeps them.
func TestInboxStandIns(t *testing.T) {
	e := newEnv(t)
	info, err := e.ctl.Create("Session")
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{FirstID, info.ID} {
		p, err := e.ctl.EnsureFor(id, 80, 24, nil)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { p.Kill(); p.WaitForExit(2 * time.Second) })
	}
	mainChat, sessChat := e.ctl.chatIDFor(FirstID), e.ctl.chatIDFor(info.ID)
	if mainChat == "" || sessChat == "" {
		t.Fatal("both have a chat")
	}
	if got := e.ctl.InboxStandIns(sessChat); got != nil {
		t.Fatalf("only main's notices move, got %v", got)
	}
	if got := e.ctl.InboxStandIns(mainChat); len(got) != 2 || got[0] != mainChat || got[1] != sessChat {
		t.Fatalf("both visible: %v", got)
	}
	if err := e.ctl.SetHidden(FirstID, true); err != nil {
		t.Fatal(err)
	}
	if got := e.ctl.InboxStandIns(mainChat); len(got) != 1 || got[0] != sessChat {
		t.Fatalf("main hidden: only the session, got %v", got)
	}
	if err := e.ctl.Close(info.ID); err != nil {
		t.Fatal(err)
	}
	// Closing the last visible one shows main again; it gets them itself.
	if got := e.ctl.InboxStandIns(mainChat); len(got) != 1 || got[0] != mainChat {
		t.Fatalf("main shown again: %v", got)
	}
}

// Review: closing or removing the last visible one shows the first again,
// so there is always a tab and a place for the notices.
func TestHide_CloseOrRemoveTheLastVisibleShowsTheFirst(t *testing.T) {
	for _, how := range []string{"close", "remove"} {
		e := newEnv(t)
		info, err := e.ctl.Create("Session")
		if err != nil {
			t.Fatal(err)
		}
		if err := e.ctl.SetHidden(FirstID, true); err != nil {
			t.Fatal(err)
		}
		if how == "close" {
			err = e.ctl.Close(info.ID)
		} else {
			err = e.ctl.Remove(info.ID)
		}
		if err != nil {
			t.Fatal(err)
		}
		if got := e.ctl.Visible(); len(got) != 1 || got[0] != FirstID {
			t.Fatalf("%s: visible = %v, want the first shown again", how, got)
		}
	}
}
