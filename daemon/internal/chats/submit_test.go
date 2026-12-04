package chats_test

import (
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/rudie-verweij/reck-connect/daemon/internal/chats"
)

// fakeClock lets Submit wait without waiting.
type fakeClock struct{ now time.Time }

func newFakeClock() *fakeClock {
	return &fakeClock{now: time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC)}
}
func (c *fakeClock) Sleep(d time.Duration) { c.now = c.now.Add(d) }
func (c *fakeClock) Now() time.Time        { return c.now }

// fakeTypist is a chat whose agent reports an event on the startOn-th
// Enter (0: never).
type fakeTypist struct {
	clock    *fakeClock
	writes   []string
	enters   int
	startOn  int
	events   uint64
	failOn   string // a write containing this fails
	typedAt  time.Time
	typed    bool
	marked   bool
	lock     sync.Mutex
	locked   bool
	unlocked bool
	// onEnter runs after each Enter, to model the user typing meanwhile.
	onEnter func(n int)
	exited  bool
}

func (f *fakeTypist) Exited() bool { return f.exited }

func (f *fakeTypist) Deliver(b []byte) error {
	if !f.locked || f.unlocked {
		return errors.New("written without the input lock held")
	}
	s := string(b)
	if f.failOn != "" && strings.Contains(s, f.failOn) {
		return errors.New("write failed")
	}
	f.writes = append(f.writes, s)
	if s == "\r" {
		f.enters++
		if f.enters == f.startOn {
			f.events++
		}
		if f.onEnter != nil {
			f.onEnter(f.enters)
		}
	} else {
		// Terminal chatter the agent reports as an event is not proof.
		f.events++
	}
	return nil
}
func (f *fakeTypist) EventsSeen() uint64 { return f.events }
func (f *fakeTypist) UnsubmittedInputAt() (time.Time, bool) {
	return f.typedAt, f.typed
}
func (f *fakeTypist) MarkUnsubmitted(at time.Time) { f.marked, f.typedAt, f.typed = true, at, true }
func (f *fakeTypist) InputLock() sync.Locker       { return lockSpy{f} }

type lockSpy struct{ f *fakeTypist }

func (l lockSpy) Lock()   { l.f.lock.Lock(); l.f.locked = true }
func (l lockSpy) Unlock() { l.f.unlocked = true; l.f.lock.Unlock() }
func (l lockSpy) TryLock() bool {
	if !l.f.lock.TryLock() {
		return false
	}
	l.f.locked = true
	return true
}

func (f *fakeTypist) pastes() int {
	n := 0
	for _, w := range f.writes {
		if strings.HasPrefix(w, "\x1b[200~") {
			n++
		}
	}
	return n
}

func submit(f *fakeTypist, confirm bool) error {
	if f.clock == nil {
		f.clock = newFakeClock()
	}
	return chats.Submit(f, "hello", chats.SubmitOptions{
		Confirm: confirm, Sleep: f.clock.Sleep, Now: f.clock.Now,
	})
}

func TestSubmitConfirmedOnFirstEnter(t *testing.T) {
	f := &fakeTypist{startOn: 1}
	if err := submit(f, true); err != nil {
		t.Fatalf("Submit: %v", err)
	}
	if f.enters != 1 || f.pastes() != 1 {
		t.Fatalf("enters=%d pastes=%d, want 1 and 1", f.enters, f.pastes())
	}
	if f.writes[0] != "\x1b[200~hello\x1b[201~" {
		t.Fatalf("paste = %q", f.writes[0])
	}
	if !f.unlocked {
		t.Fatal("the input lock must be released")
	}
}

// The bug in #220: the first Enter is swallowed, the second submits.
func TestSubmitPressesEnterAgainWhenTheFirstIsSwallowed(t *testing.T) {
	f := &fakeTypist{startOn: 2}
	if err := submit(f, true); err != nil {
		t.Fatalf("Submit: %v", err)
	}
	if f.enters != 2 || f.pastes() != 1 {
		t.Fatalf("enters=%d pastes=%d, want 2 and 1", f.enters, f.pastes())
	}
}

// The retry waits long enough that an ordinary, slightly slow hook does
// not get a second Enter.
func TestSubmitFirstRetryIsNotTooEarly(t *testing.T) {
	f := &fakeTypist{clock: newFakeClock()}
	start := f.clock.Now()
	var second time.Time
	f.onEnter = func(n int) {
		if n == 2 {
			second = f.clock.Now()
		}
	}
	_ = submit(f, true)
	if got := second.Sub(start); got < 1500*time.Millisecond {
		t.Fatalf("second Enter after %v, want at least 1.5 s", got)
	}
}

func TestSubmitReportsNotSubmittedMarksTheDraftAndNeverPastesTwice(t *testing.T) {
	f := &fakeTypist{clock: newFakeClock()}
	start := f.clock.Now()
	err := submit(f, true)
	if !errors.Is(err, chats.ErrNotSubmitted) {
		t.Fatalf("err = %v, want ErrNotSubmitted", err)
	}
	if f.pastes() != 1 || f.enters != chats.SubmitTries {
		t.Fatalf("pastes=%d enters=%d, want 1 and %d", f.pastes(), f.enters, chats.SubmitTries)
	}
	if !f.marked {
		t.Fatal("the stuck text must be marked as unsubmitted, so the next writer does not append to it")
	}
	if waited := f.clock.Now().Sub(start); waited > chats.DefaultSubmitBudget+chats.SubmitGap+100*time.Millisecond {
		t.Fatalf("waited %v, over the budget", waited)
	}
}

func TestSubmitDoesNotRetryOverTheUsersTyping(t *testing.T) {
	f := &fakeTypist{clock: newFakeClock()}
	f.onEnter = func(int) { f.typedAt, f.typed = f.clock.Now().Add(time.Millisecond), true }
	err := submit(f, true)
	if !errors.Is(err, chats.ErrNotSubmitted) {
		t.Fatalf("err = %v, want ErrNotSubmitted", err)
	}
	if f.enters != 1 {
		t.Fatalf("enters = %d: a retry would submit the user's half-written text", f.enters)
	}
}

func TestSubmitWithoutConfirmPressesEnterOnce(t *testing.T) {
	f := &fakeTypist{} // never reports, as a mid-turn or Codex chat
	if err := submit(f, false); err != nil {
		t.Fatalf("Submit: %v", err)
	}
	if f.enters != 1 || f.marked {
		t.Fatalf("enters=%d marked=%v, want 1 and false", f.enters, f.marked)
	}
}

func TestSubmitStopsWhenThePasteFails(t *testing.T) {
	f := &fakeTypist{failOn: "\x1b[200~"}
	if err := submit(f, true); err == nil || errors.Is(err, chats.ErrNotSubmitted) {
		t.Fatalf("err = %v, want the write error", err)
	}
	if f.enters != 0 || !f.unlocked {
		t.Fatalf("enters=%d unlocked=%v after a failed paste", f.enters, f.unlocked)
	}
}

func TestSubmitWaitsTheGapBeforeTheFirstEnter(t *testing.T) {
	f := &fakeTypist{clock: newFakeClock(), startOn: 1}
	start := f.clock.Now()
	var first time.Time
	f.onEnter = func(n int) {
		if n == 1 {
			first = f.clock.Now()
		}
	}
	if err := submit(f, true); err != nil {
		t.Fatal(err)
	}
	if first.Sub(start) < chats.SubmitGap {
		t.Fatalf("Enter %v after the paste, want at least %v", first.Sub(start), chats.SubmitGap)
	}
}

func TestSubmitTinyBudgetStillChecksOnce(t *testing.T) {
	f := &fakeTypist{clock: newFakeClock(), startOn: 1}
	err := chats.Submit(f, "hello", chats.SubmitOptions{
		Confirm: true, Budget: time.Millisecond, Sleep: f.clock.Sleep, Now: f.clock.Now,
	})
	if err != nil {
		t.Fatalf("Submit: %v", err)
	}
}

// The checks that decide whether to type at all run under the input lock,
// so nothing can change between them and the paste.
func TestSubmitRunsReadyUnderTheLockAndStopsOnItsError(t *testing.T) {
	f := &fakeTypist{clock: newFakeClock(), startOn: 1}
	refused := errors.New("refused")
	err := chats.Submit(f, "hello", chats.SubmitOptions{
		Sleep: f.clock.Sleep, Now: f.clock.Now,
		Ready: func() (bool, error) {
			if !f.locked {
				t.Error("Ready must run with the input lock held")
			}
			return false, refused
		},
	})
	if !errors.Is(err, refused) || len(f.writes) != 0 || !f.unlocked {
		t.Fatalf("err=%v writes=%q unlocked=%v", err, f.writes, f.unlocked)
	}
}

func TestSubmitReadyDecidesWhetherToConfirm(t *testing.T) {
	f := &fakeTypist{clock: newFakeClock()} // never takes it
	err := chats.Submit(f, "hello", chats.SubmitOptions{
		Confirm: true, Sleep: f.clock.Sleep, Now: f.clock.Now,
		Ready: func() (bool, error) { return false, nil }, // e.g. it is mid-turn
	})
	if err != nil || f.enters != 1 {
		t.Fatalf("err=%v enters=%d, want nil and 1", err, f.enters)
	}
}

func TestSubmitGivesUpWaitingForTheLockAtTheDeadline(t *testing.T) {
	f := &fakeTypist{clock: newFakeClock(), startOn: 1}
	f.lock.Lock() // another writer is typing
	defer f.lock.Unlock()
	err := chats.Submit(f, "hello", chats.SubmitOptions{
		Sleep: f.clock.Sleep, Now: f.clock.Now, LockBy: f.clock.Now().Add(time.Second),
	})
	if !errors.Is(err, chats.ErrChatBusy) || len(f.writes) != 0 {
		t.Fatalf("err=%v writes=%q, want ErrChatBusy and nothing typed", err, f.writes)
	}
}

func TestSubmitReportsAChatThatExitedAsClosed(t *testing.T) {
	f := &fakeTypist{clock: newFakeClock()}
	f.onEnter = func(int) { f.exited = true }
	err := submit(f, true)
	if !errors.Is(err, chats.ErrChatClosed) {
		t.Fatalf("err = %v, want ErrChatClosed", err)
	}
	if f.marked || f.enters != 1 {
		t.Fatalf("marked=%v enters=%d: a closed chat gets no retry and no draft mark", f.marked, f.enters)
	}
	g := &fakeTypist{clock: newFakeClock(), failOn: "\r", exited: true}
	if err := submit(g, true); !errors.Is(err, chats.ErrChatClosed) {
		t.Fatalf("a failed write to an exited chat: %v, want ErrChatClosed", err)
	}
}
