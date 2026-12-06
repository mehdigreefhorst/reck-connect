package chats

import (
	"context"
	"os"
	"sort"
	"time"

	"github.com/rudie-verweij/reck-connect/daemon/internal/pty"
	"github.com/rudie-verweij/reck-connect/proto"
)

// Bounds of GET /chats/messages (#289).
const (
	DefaultMessagesLimit = 500
	MaxMessagesLimit     = 2000
	MaxMessagesRange     = 31 * 24 * time.Hour
	// maxMessageRunes cuts one message's text, so the limit bounds memory.
	maxMessageRunes = 8000
)

// MessagesQuery selects messages written in [From, To), optionally of
// one project, one chat or one role.
type MessagesQuery struct {
	From, To                time.Time
	ProjectID, ChatID, Role string
	Limit                   int
}

type timedEntry struct {
	at time.Time
	e  proto.ChatMessageEntry
}

// MessagesBetween lists the user and assistant messages of every chat
// (the orchestrator's own excepted) written in the query's range, oldest
// first. truncated: there were more than the limit; the earliest are
// returned. A read cut short by ctx is an error, never a partial list.
func (l *Lister) MessagesBetween(ctx context.Context, q MessagesQuery) (msgs []proto.ChatMessageEntry, truncated bool, err error) {
	limit := q.Limit
	if limit <= 0 {
		limit = DefaultMessagesLimit
	}
	limit = min(limit, MaxMessagesLimit)
	all, err := l.List(Filter{ProjectID: q.ProjectID})
	if err != nil {
		return nil, false, err
	}
	var kept []timedEntry
	for _, c := range all {
		if err := ctx.Err(); err != nil {
			return nil, false, err
		}
		if pty.IsHiddenProjectID(c.ProjectID) || c.Kind != proto.PaneKindClaude || c.SessionID == "" || (q.ChatID != "" && c.ID != q.ChatID) {
			continue
		}
		mine, err := l.chatMessages(ctx, c, q, limit)
		if err != nil {
			return nil, false, err
		}
		kept = append(kept, mine...)
		sort.SliceStable(kept, func(i, j int) bool { return kept[i].at.Before(kept[j].at) })
		if len(kept) > limit {
			kept, truncated = kept[:limit], true
		}
	}
	out := make([]proto.ChatMessageEntry, len(kept))
	for i, k := range kept {
		out[i] = k.e
	}
	return out, truncated, nil
}

// chatMessages reads one chat's messages in range, at most limit+1 (one
// more than fits tells the caller there were more).
func (l *Lister) chatMessages(ctx context.Context, c proto.Chat, q MessagesQuery, limit int) ([]timedEntry, error) {
	path, ok := l.Src.TranscriptPath(c.ProjectID, c.SessionID)
	if !ok {
		return nil, nil
	}
	// Written to last before the range: nothing in it.
	if st, err := os.Stat(path); err != nil || st.ModTime().Before(q.From) {
		return nil, nil
	}
	var mine []timedEntry
	err := scanMessages(path, func(m proto.ChatMessage) bool {
		if ctx.Err() != nil {
			return false
		}
		at, err := time.Parse(time.RFC3339Nano, m.At)
		switch {
		case err != nil:
			return true
		case !at.Before(q.To):
			return false // a transcript only grows: the rest is later
		case at.Before(q.From), q.Role != "" && m.Role != q.Role:
			return true
		}
		m.At = at.UTC().Format(time.RFC3339Nano)
		m.Text = cutRunes(m.Text, maxMessageRunes)
		mine = append(mine, timedEntry{at: at, e: proto.ChatMessageEntry{ChatMessage: m, ChatID: c.ID,
			ProjectID: c.ProjectID, ProjectName: c.ProjectName, ChatName: c.Name, PaneID: c.PaneID}})
		return len(mine) <= limit
	})
	if err == nil {
		err = ctx.Err()
	}
	return mine, err
}

func cutRunes(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}
