package orchestrator

import (
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/rudie-verweij/reck-connect/daemon/internal/events"
	"github.com/rudie-verweij/reck-connect/daemon/internal/inbox"
)

// uncoverEnv: main hidden, one session visible and standing in for it,
// main subscribed to "issues", and one notice posted there since.
type uncoverEnv struct {
	*env
	st                *inbox.Store
	sess              Info
	mainChat, sessCht string
	notice            string
}

func newUncoverEnv(t *testing.T) uncoverEnv {
	t.Helper()
	e := newEnv(t)
	sess, err := e.ctl.Create("Session")
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{FirstID, sess.ID} {
		p, err := e.ctl.EnsureFor(id, 80, 24, nil)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { p.Kill(); p.WaitForExit(2 * time.Second) })
	}
	st, err := inbox.Open(t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	e.ctl.cfg.Inbox = st
	st.SetStandIns(e.ctl.InboxStandIns)
	u := uncoverEnv{env: e, st: st, sess: sess, mainChat: e.ctl.chatIDFor(FirstID), sessCht: e.ctl.chatIDFor(sess.ID)}
	if err := st.CreateInbox("issues"); err != nil {
		t.Fatal(err)
	}
	if err := st.Subscribe("issues", u.mainChat); err != nil {
		t.Fatal(err)
	}
	if err := e.ctl.SetHidden(FirstID, true); err != nil {
		t.Fatal(err)
	}
	if u.notice, err = st.PostInternal("issues", inbox.Message{From: "decision page", Title: "Decision page done"}); err != nil {
		t.Fatal(err)
	}
	if got := st.Pending(u.mainChat); len(got) != 0 {
		t.Fatalf("hidden main must not see it: %v", got)
	}
	return u
}

func pendingIDs(st *inbox.Store, chat string) []string {
	var out []string
	for _, m := range st.Pending(chat) {
		out = append(out, m.ID)
	}
	return out
}

// #298: the last stand-in closes or is removed before reading the notice;
// main, shown again, gets it.
func TestUncover_LastStandInGoesUnread(t *testing.T) {
	for _, how := range []string{"close", "remove"} {
		u := newUncoverEnv(t)
		var err error
		if how == "close" {
			err = u.ctl.Close(u.sess.ID)
		} else {
			err = u.ctl.Remove(u.sess.ID)
		}
		if err != nil {
			t.Fatal(err)
		}
		if got := pendingIDs(u.st, u.mainChat); !slices.Equal(got, []string{u.notice}) {
			t.Fatalf("%s: main back has %v, want %s", how, got, u.notice)
		}
	}
}

// Read and done (not mid-turn): main does not get it again.
func TestUncover_ReadByAnIdleStandInStaysSkipped(t *testing.T) {
	u := newUncoverEnv(t)
	if err := u.st.MarkRead(u.sessCht, u.st.Pending(u.sessCht)); err != nil {
		t.Fatal(err)
	}
	if err := u.ctl.Close(u.sess.ID); err != nil {
		t.Fatal(err)
	}
	if got := pendingIDs(u.st, u.mainChat); len(got) != 0 {
		t.Fatalf("main back has %v; the session read it and finished", got)
	}
}

// Read, but closed mid-turn: it may not have been acted on, so main gets it.
func TestUncover_ClosedMidTurnGivesItBack(t *testing.T) {
	u := newUncoverEnv(t)
	if err := u.st.MarkRead(u.sessCht, u.st.Pending(u.sessCht)); err != nil {
		t.Fatal(err)
	}
	p, ok := u.ctl.PaneFor(u.sess.ID)
	if !ok {
		t.Fatal("no session pane")
	}
	p.RecordEvent(events.Event{Kind: events.KindUserPrompt, At: time.Now()})
	if err := u.ctl.Close(u.sess.ID); err != nil {
		t.Fatal(err)
	}
	if got := pendingIDs(u.st, u.mainChat); !slices.Equal(got, []string{u.notice}) {
		t.Fatalf("main back has %v, want %s", got, u.notice)
	}
}

// Hiding the last visible session is refused, so its notice stays with it.
func TestUncover_HidingTheLastStandInIsRefused(t *testing.T) {
	u := newUncoverEnv(t)
	if err := u.ctl.SetHidden(u.sess.ID, true); !errors.Is(err, ErrLastVisible) {
		t.Fatalf("want ErrLastVisible, got %v", err)
	}
	if got := pendingIDs(u.st, u.sessCht); !slices.Equal(got, []string{u.notice}) {
		t.Fatalf("the session keeps it: %v", got)
	}
}
