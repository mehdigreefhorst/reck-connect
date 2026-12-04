package chats

import (
	"errors"
	"strings"
	"time"

	"github.com/rudie-verweij/reck-connect/daemon/internal/pty"
	"github.com/rudie-verweij/reck-connect/proto"
)

var (
	// ErrChatClosed: the chat has no pane; it must be resumed first.
	ErrChatClosed = errors.New("that chat is closed; resume it first")
	// ErrChatNeedsUser: the chat is showing a question or permission prompt.
	ErrChatNeedsUser = errors.New("That chat is waiting on a question or permission prompt. Answer it there, or tell me exactly what to reply.")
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
	// DefaultReadyTimeout is how long Send waits for a starting agent. It
	// stays under the 15 s limit of a request relayed through a satellite.
	DefaultReadyTimeout = 12 * time.Second
	readyPoll           = 50 * time.Millisecond
	// submitGap separates the pasted text from the Enter that submits it,
	// so a terminal UI does not take the Enter as part of the paste.
	submitGap = 150 * time.Millisecond
	// DraftWindow: unsent text typed this recently means the user is
	// still writing. Older text is taken to be abandoned (deleted
	// character by character, which the pane cannot see).
	DraftWindow = 60 * time.Second

	pasteStart = "\x1b[200~"
	pasteEnd   = "\x1b[201~"
)

// SendOptions tunes Send; the zero value is right outside tests.
type SendOptions struct {
	ReadyTimeout time.Duration
	// Orchestrator is the orchestrator sending (id and machine), so the
	// turn's report goes back to it. Set by the daemon from the orchestrator's
	// credential (or by the bridge), never from what a model wrote.
	Orchestrator pty.Sender
}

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
//   - a sleeping chat is woken, and the text held until its agent is up;
//   - a chat whose agent is still starting is waited for;
//   - a chat showing a question or permission prompt is refused;
//   - a Claude chat that is mid-turn takes the text and queues it itself
//     (queued is true); a Codex chat that is mid-turn is refused.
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
	timeout := opts.ReadyTimeout
	if timeout <= 0 {
		timeout = DefaultReadyTimeout
	}
	deadline := time.Now().Add(timeout)
	for !pane.ReadyForInput() {
		if pane.AgentState() == proto.AgentStateAttention {
			return false, ErrChatNeedsUser
		}
		if pane.State() == proto.PaneStateExited {
			return false, ErrChatClosed
		}
		if time.Now().After(deadline) {
			return false, ErrChatNotReady
		}
		time.Sleep(readyPoll)
	}
	working := pane.AgentState() == proto.AgentStateWorking
	if working && pane.Kind == proto.PaneKindCodex {
		return false, ErrCodexBusy
	}
	if at, typing := pane.UnsubmittedInputAt(); typing && time.Since(at) < DraftWindow {
		return false, ErrChatHasDraft
	}
	if err := m.DeliverInput(pane, []byte(pasteStart+text+pasteEnd)); err != nil {
		return false, err
	}
	if pane.State() != proto.PaneStateHibernated {
		time.Sleep(submitGap)
	}
	if err := m.DeliverInput(pane, []byte("\r")); err != nil {
		return false, err
	}
	pane.MarkOrchestratorTurn(time.Now(), opts.Orchestrator)
	return working, nil
}
