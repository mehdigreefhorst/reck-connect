package chats

import (
	"errors"
	"strings"
	"time"

	"github.com/rudie-verweij/reck-connect/daemon/internal/events"
	"github.com/rudie-verweij/reck-connect/daemon/internal/pty"
	"github.com/rudie-verweij/reck-connect/proto"
)

var (
	// ErrChatClosed: the chat has no pane; it must be resumed first.
	ErrChatClosed = errors.New("that chat is closed; resume it first")
	// ErrChatNeedsUser: the chat is showing a question or permission prompt.
	ErrChatNeedsUser = errors.New("That chat is waiting on a question or permission prompt, so nothing was sent. If it is a question, read_chat shows it and answer_question answers it with what the user said; a permission prompt only the user answers, in the pane.")
	// ErrCodexBusy: Codex is mid-turn; what it does with typed input then
	// has not been established, so nothing is sent.
	ErrCodexBusy = errors.New("Codex chat is busy; try again when its turn has finished")
	// ErrChatHasDraft: the user is in the middle of typing into the chat.
	// Submitting now would send their half-written text along.
	ErrChatHasDraft = errors.New("The user has unsent text in that chat's input, typed in the last minute. Sending now would submit it too. Nothing was sent: try again once they have sent or cleared it.")
	// ErrChatNotReady: the agent has not come up within the wait.
	ErrChatNotReady = errors.New("that chat is still starting, or is waiting on a question in its pane; nothing was sent")
)

const (
	// DefaultReadyTimeout is how long Send waits for an agent that is
	// starting or waking. With the submit budget and gap the whole Send
	// stays under 12 s, inside the 14 s a satellite gives a relayed call
	// (satellite/renderer/src/orchestrate/bridge.ts).
	DefaultReadyTimeout = 8 * time.Second
	readyPoll           = 50 * time.Millisecond
	// DraftWindow: unsent text typed this recently means the user is
	// still writing. Older text is taken to be abandoned (deleted
	// character by character, which the pane cannot see).
	DraftWindow = 60 * time.Second
)

// SendOptions tunes Send; the zero value is right outside tests.
type SendOptions struct {
	ReadyTimeout time.Duration
	SubmitBudget time.Duration
	// Orchestrator is the orchestrator sending (id and machine), so the
	// turn's report goes back to it. Set by the daemon from the orchestrator's
	// credential (or by the bridge), never from what a model wrote.
	Orchestrator pty.Sender
	// ByUser: the user sent it (the Continue of a resumed chat, clicked in
	// the pane), so the turn is not marked as an orchestrator's.
	ByUser bool
	// Interrupt stops a running Claude turn first, as the user's Esc does,
	// so the message is taken at once rather than at the next step (#363).
	Interrupt bool
}

// InterruptPause is how long Send waits after its Esc, so Claude Code is
// back at its prompt before the message is pasted.
var InterruptPause = 500 * time.Millisecond

// sanitize makes text safe to paste: no escape sequences (which could end
// the paste early) and no control characters other than newline and tab.
func sanitize(text string) string {
	text = strings.ReplaceAll(text, "\r\n", "\n")
	return strings.Map(func(r rune) rune {
		if r == '\n' || r == '\t' {
			return r
		}
		if r == '\r' {
			return '\n'
		}
		if r < 0x20 || r == 0x7f {
			return -1
		}
		return r
	}, text)
}

// Send types text into a chat and submits it, as if the user had. It is
// the one place that decides whether a chat can take input now:
//
//   - a sleeping chat is woken, and Send waits until its agent is up;
//   - a chat whose agent is still starting is waited for;
//   - a chat showing a question or permission prompt is refused;
//   - a Claude chat that is mid-turn takes the text and queues it itself
//     (queued is true); a Codex chat that is mid-turn is refused.
//
// For an idle Claude chat, Send returns only once the chat showed it took
// the text, or ErrNotSubmitted (see Submit).
func Send(m *pty.Manager, l *Lister, chatID, text string, opts SendOptions) (queued bool, err error) {
	text = strings.TrimSpace(sanitize(text))
	if text == "" {
		return false, errors.New("message is empty")
	}
	chat, err := l.Find(chatID)
	if err != nil {
		return false, err
	}
	if chat.State == proto.ChatStateClosed || chat.PaneID == "" {
		return false, ErrChatClosed
	}
	pane, ok := m.PaneByID(chat.PaneID)
	if !ok {
		return false, ErrChatClosed
	}
	return SendToPane(m, pane, text, opts)
}

// SendToPane is Send for a pane already in hand (the Continue of a resumed
// chat, which the user clicks on the pane itself). text must already be
// clean; Send sanitizes and trims its own.
func SendToPane(m *pty.Manager, pane *pty.Pane, text string, opts SendOptions) (queued bool, err error) {
	timeout := opts.ReadyTimeout
	if timeout <= 0 {
		timeout = DefaultReadyTimeout
	}
	deadline := time.Now().Add(timeout)
	for {
		if err := waitForInput(m, pane, deadline); err != nil {
			return false, nothingSent{err}
		}
		var working bool
		err = Submit(NewPaneTypist(m, pane), text, SubmitOptions{
			Budget: opts.SubmitBudget,
			Sender: sendSender(opts),
			LockBy: deadline,
			// Decided under the input lock: another writer may have held it
			// for seconds, during which the chat could start a turn, go to
			// sleep, or be left with a stuck message.
			Ready: func() (bool, error) {
				if pane.Waking() || pane.State() != proto.PaneStateRunning {
					return false, errNotUp
				}
				// HasOpenPrompt too: a subagent's tool event makes a chat
				// look working while a dialog is still on screen.
				if pane.AgentState() == proto.AgentStateAttention || pane.HasOpenPrompt() {
					return false, ErrChatNeedsUser
				}
				if !pane.ReadyForInput() {
					return false, errNotUp
				}
				working = pane.AgentState() == proto.AgentStateWorking
				if working && pane.Kind == proto.PaneKindCodex {
					return false, ErrCodexBusy
				}
				if at, typing := pane.UnsubmittedInputAt(); typing && time.Since(at) < DraftWindow {
					return false, ErrChatHasDraft
				}
				if working && opts.Interrupt && pane.Kind == proto.PaneKindClaude {
					if err := interrupt(m, pane); err != nil {
						return false, err
					}
					working = false
				}
				return !working && pane.Kind == proto.PaneKindClaude, nil
			},
		})
		if errors.Is(err, errNotUp) {
			continue // it went to sleep or restarted meanwhile: wait again
		}
		if err != nil {
			if refusedBeforeTyping(err) {
				err = nothingSent{err}
			}
			if errors.Is(err, ErrNotSubmitted) && !opts.ByUser && opts.Orchestrator.ID != "" {
				// The task is in the input box: if the user presses Enter on
				// it, it is still this orchestrator's chat (#363).
				pane.Attach(opts.Orchestrator, time.Now())
			}
			return false, err
		}
		if !opts.ByUser {
			pane.MarkOrchestratorTurn(time.Now(), opts.Orchestrator)
		}
		return working, nil
	}
}

// interrupt stops the pane's running turn as the user's Esc does: the
// keystroke, and the interrupt event the websocket handler records for
// it, since Claude Code fires no hook on Esc. Caller holds the input lock.
func interrupt(m *pty.Manager, pane *pty.Pane) error {
	if err := m.DeliverInput(pane, []byte{0x1b}); err != nil {
		return writeFailed(NewPaneTypist(m, pane), "stopping the turn", err)
	}
	e := events.Event{ID: events.NewID(), PaneID: pane.ID, ProjectID: pane.ProjectID,
		Agent: "user", Kind: events.KindUserInterrupt, At: time.Now().UTC()}
	pane.RecordEvent(e)
	m.NotifyPaneEvent(pane, e)
	time.Sleep(InterruptPause)
	return nil
}

// Attach makes orch the orchestrator chatID reports to and asks, with
// nothing typed (attach_chat, #363).
func Attach(m *pty.Manager, l *Lister, chatID string, orch pty.Sender) error {
	chat, err := l.Find(chatID)
	if err != nil {
		return err
	}
	pane, ok := m.PaneByID(chat.PaneID)
	if chat.State == proto.ChatStateClosed || chat.PaneID == "" || !ok {
		return ErrChatClosed
	}
	pane.Attach(orch, time.Now())
	return nil
}

// ErrNothingSent marks a send that failed before anything was typed into
// the chat (it was not up in time, needed the user, was busy, or had the
// user's draft). Matched with errors.Is; the error's own kind and message
// are kept.
var ErrNothingSent = errors.New("nothing was sent")

type nothingSent struct{ error }

func (e nothingSent) Is(target error) bool { return target == ErrNothingSent }
func (e nothingSent) Unwrap() error        { return e.error }

// refusedBeforeTyping: Submit's refusals that come before its paste (the
// input lock, or the Ready check under it).
func refusedBeforeTyping(err error) bool {
	for _, e := range []error{ErrChatBusy, ErrChatNeedsUser, ErrCodexBusy, ErrChatHasDraft} {
		if errors.Is(err, e) {
			return true
		}
	}
	return false
}

// errNotUp: between waitForInput and the input lock the pane stopped being
// able to take input; Send waits for it again.
var errNotUp = errors.New("chat is not up")

// waitForInput waits until the pane's agent is up and can take input,
// waking it first if it is asleep. A pane going to sleep or waking up is
// waited out: input written then is queued and flushed, paste and Enter
// together, the moment the next agent starts.
func waitForInput(m *pty.Manager, pane *pty.Pane, deadline time.Time) error {
	for {
		switch {
		case pane.State() == proto.PaneStateExited:
			return ErrChatClosed
		case pane.Waking():
		case pane.State() == proto.PaneStateHibernated:
			// Concurrent wakes share one, so a second call is harmless.
			go func() { _ = m.WakePane(pane.ID) }()
		case pane.ReadyForInput():
			return nil
		case pane.AgentState() == proto.AgentStateAttention:
			return ErrChatNeedsUser
		}
		if time.Now().After(deadline) {
			return ErrChatNotReady
		}
		time.Sleep(readyPoll)
	}
}

// PaneTypist is a pane as Submit types into it: input goes through
// Manager.DeliverInput, which knows about sleeping panes.
type PaneTypist struct {
	*pty.Pane
	m *pty.Manager
}

// NewPaneTypist wraps a pane of m.
func NewPaneTypist(m *pty.Manager, p *pty.Pane) *PaneTypist { return &PaneTypist{Pane: p, m: m} }

// Deliver writes b to the pane's agent.
func (t *PaneTypist) Deliver(b []byte) error { return t.m.DeliverInput(t.Pane, b) }

// Exited reports that the pane's agent has gone for good.
func (t *PaneTypist) Exited() bool { return t.State() == proto.PaneStateExited }

// sendSender is who a Send's text is from, for the chat's journal.
func sendSender(opts SendOptions) string {
	if opts.ByUser || opts.Orchestrator.ID == "" {
		return "user"
	}
	return OrchestratorSender(opts.Orchestrator, "")
}
