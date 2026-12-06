package chats

import (
	"regexp"
	"strings"

	"github.com/rudie-verweij/reck-connect/daemon/internal/pty"
	"github.com/rudie-verweij/reck-connect/proto"
)

const (
	// DefaultReadMessages and MaxReadMessages bound Read.
	DefaultReadMessages = 20
	MaxReadMessages     = 100
	terminalTailBytes   = 8192
)

// ansiRe matches the escape sequences a terminal replay carries, so the
// text handed to a model is the visible characters only.
var ansiRe = regexp.MustCompile(`\x1b\[[0-9;?<=>]*[ -/]*[@-~]|\x1b\][^\x07\x1b]*(?:\x07|\x1b\\)|\x1b[@-Z\\-_]|[\x00-\x08\x0b\x0c\x0e-\x1f]`)

func stripTerminal(b []byte) string {
	return strings.TrimSpace(ansiRe.ReplaceAllString(strings.ReplaceAll(string(b), "\r\n", "\n"), ""))
}

// Read returns a chat's last n user and assistant messages and, when it
// is running, the tail of its terminal with escape sequences removed.
func Read(m *pty.Manager, l *Lister, chatID string, n int) (proto.ChatReadResponse, error) {
	switch {
	case n <= 0:
		n = DefaultReadMessages
	case n > MaxReadMessages:
		n = MaxReadMessages
	}
	chat, err := l.Find(chatID)
	if err != nil {
		return proto.ChatReadResponse{}, err
	}
	out := proto.ChatReadResponse{Chat: chat, Messages: []proto.ChatMessage{}}
	out.Summaries = l.Summaries3(chat)
	if chat.Kind == proto.PaneKindClaude && chat.SessionID != "" {
		if path, found := m.TranscriptPath(chat.ProjectID, chat.SessionID); found {
			msgs, err := ReadMessages(path, n)
			if err != nil {
				return proto.ChatReadResponse{}, err
			}
			out.Messages = msgs
		}
	}
	if chat.State == proto.ChatStateRunning && chat.PaneID != "" {
		if pane, found := m.PaneByID(chat.PaneID); found {
			out.Terminal = stripTerminal(pane.ReplayTail(terminalTailBytes))
			out.Question = QuestionOf(pane)
		}
	}
	return out, nil
}
