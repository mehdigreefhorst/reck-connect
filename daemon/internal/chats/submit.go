package chats

import (
	"errors"
	"fmt"
	"sync"
	"time"
)

// ErrNotSubmitted: the text was typed but the chat never showed that it
// took it. It says not to send again, because the text is probably still
// in the input box and a second send would type it twice.
var ErrNotSubmitted = errors.New("The message was typed into the chat, but the chat did not show that it took it: it is probably still in that chat's input box. Do not send it again (it would be typed twice). Press Enter in that chat, or check it.")

// ErrChatBusy: another message was being typed into the chat for longer
// than the caller could wait.
var ErrChatBusy = errors.New("another message is being typed into that chat; nothing was sent. Try again in a few seconds")

const (
	// SubmitGap separates the pasted text from the Enter that submits it,
	// so a terminal UI does not take the Enter as part of the paste.
	SubmitGap = 150 * time.Millisecond
	// SubmitTries is how many times Enter is pressed before giving up.
	SubmitTries = 2
	// DefaultSubmitBudget is how long Submit waits, in all, for proof the
	// chat took the text: half before the second Enter, half after.
	// Observed on the station: the proof comes 0.5 to 1 s after Enter, so
	// the second Enter (after 1.75 s) is rarely pressed on a chat that
	// was merely slow.
	DefaultSubmitBudget = 3500 * time.Millisecond
	submitPoll          = 50 * time.Millisecond

	pasteStart = "\x1b[200~"
	pasteEnd   = "\x1b[201~"
)

// Typist is a chat's input as Submit needs it. *PaneTypist is the real
// one.
type Typist interface {
	Deliver([]byte) error
	// EventsSeen counts the agent's hook events so far.
	EventsSeen() uint64
	UnsubmittedInputAt() (time.Time, bool)
	MarkUnsubmitted(at time.Time)
	InputLock() sync.Locker
	// Exited: the chat's agent is gone; nothing typed now will be read.
	Exited() bool
}

// SubmitOptions tunes Submit.
type SubmitOptions struct {
	// Confirm: wait for proof that the chat took the text, and press
	// Enter again if it did not come. Only for a Claude chat that is not
	// mid-turn: a mid-turn chat queues the text and reports nothing until
	// that turn runs, and what Enter does in an empty Codex input is
	// unverified.
	Confirm bool
	// Budget is the whole wait for proof; DefaultSubmitBudget if zero.
	Budget time.Duration
	// Ready, if set, runs once the input lock is held and before anything
	// is typed: the caller's checks (a prompt showing, a draft, mid-turn)
	// belong here, so nothing can change between them and the paste. Its
	// result replaces Confirm; an error stops Submit with nothing typed.
	Ready func() (confirm bool, err error)
	// Sender, if set, is who the text is from (user, orchestrator:<id>,
	// system): the chat's prompt hook is matched to it by text.
	Sender string
	// LockBy: give up with ErrChatBusy if another writer still holds the
	// input lock then. Zero waits as long as it takes.
	LockBy time.Time
	// Sleep and Now are time.Sleep and time.Now outside tests.
	Sleep func(time.Duration)
	Now   func() time.Time
}

// Submit pastes text into a chat and presses Enter, as the user would,
// holding the chat's input lock throughout. With Confirm it then waits for
// proof that the chat took it: any hook event after the Enter (a prompt
// submitted, a tool, a permission question, a session start for /clear).
// If none comes it presses Enter again, unless the user has typed since:
// an Enter on an empty input does nothing, but on the user's draft it
// would submit it. The text itself is never pasted twice.
func Submit(t Typist, text string, o SubmitOptions) error {
	if o.Budget <= 0 {
		o.Budget = DefaultSubmitBudget
	}
	if o.Sleep == nil {
		o.Sleep = time.Sleep
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	lock := t.InputLock()
	if !acquire(lock, o) {
		return ErrChatBusy
	}
	defer lock.Unlock()
	if o.Ready != nil {
		confirm, err := o.Ready()
		if err != nil {
			return err
		}
		o.Confirm = confirm
	}

	if err := t.Deliver([]byte(pasteStart + text + pasteEnd)); err != nil {
		return writeFailed(t, "typing the message", err)
	}
	if n, ok := t.(interface {
		NoteTyped(text, sender string, at time.Time)
	}); ok && o.Sender != "" {
		n.NoteTyped(text, o.Sender, o.Now())
	}
	o.Sleep(SubmitGap)
	before := t.EventsSeen()
	firstEnter := o.Now()
	perTry := o.Budget / SubmitTries
	for try := 0; try < SubmitTries; try++ {
		if try > 0 && (t.Exited() || userTypedSince(t, firstEnter)) {
			break
		}
		if err := t.Deliver([]byte("\r")); err != nil {
			return writeFailed(t, "pressing Enter", err)
		}
		if !o.Confirm || waitForEvent(t, before, perTry, o.Sleep) {
			return nil
		}
	}
	if t.Exited() {
		return ErrChatClosed
	}
	if !userTypedSince(t, firstEnter) {
		t.MarkUnsubmitted(o.Now())
	}
	return ErrNotSubmitted
}

// acquire takes the input lock, waiting no later than o.LockBy if set.
func acquire(lock sync.Locker, o SubmitOptions) bool {
	if o.LockBy.IsZero() {
		lock.Lock()
		return true
	}
	tl, ok := lock.(interface{ TryLock() bool })
	if !ok {
		lock.Lock()
		return true
	}
	for !tl.TryLock() {
		if !o.Now().Before(o.LockBy) {
			return false
		}
		o.Sleep(submitPoll)
	}
	return true
}

func writeFailed(t Typist, doing string, err error) error {
	if t.Exited() {
		return ErrChatClosed
	}
	return fmt.Errorf("%s: %w", doing, err)
}

// waitForEvent polls until an event newer than before arrives or wait has
// passed. It always checks at least once.
func waitForEvent(t Typist, before uint64, wait time.Duration, sleep func(time.Duration)) bool {
	for waited := time.Duration(0); ; waited += submitPoll {
		if t.EventsSeen() > before {
			return true
		}
		if waited >= wait {
			return false
		}
		sleep(submitPoll)
	}
}

func userTypedSince(t Typist, since time.Time) bool {
	at, typed := t.UnsubmittedInputAt()
	return typed && at.After(since)
}
