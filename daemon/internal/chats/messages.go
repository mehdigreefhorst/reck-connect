package chats

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"sort"
	"time"
	"unicode/utf8"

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
// first. When there were more than the limit, next is where the next page
// starts: this page holds everything before next and nothing at or after
// it, so paging from next neither skips nor repeats a message. (Ties at
// one instant go to the next page whole; only more than limit messages at
// a single instant could lose some.) A read cut short by ctx is an error,
// never a partial list.
func (l *Lister) MessagesBetween(ctx context.Context, q MessagesQuery) (msgs []proto.ChatMessageEntry, next time.Time, err error) {
	limit := q.Limit
	if limit <= 0 {
		limit = DefaultMessagesLimit
	}
	limit = min(limit, MaxMessagesLimit)
	f := Filter{ProjectID: q.ProjectID}
	if q.ChatID != "" {
		if _, project, _, _, err := ParseID(q.ChatID); err == nil {
			f.ProjectID = project
		}
	}
	all, err := l.List(f)
	if err != nil {
		return nil, time.Time{}, err
	}
	// The earliest limit+1 overall: one more than fits says where the
	// next page starts.
	var kept []timedEntry
	for _, c := range all {
		if err := ctx.Err(); err != nil {
			return nil, time.Time{}, err
		}
		if pty.IsHiddenProjectID(c.ProjectID) || c.Kind != proto.PaneKindClaude || c.SessionID == "" || (q.ChatID != "" && c.ID != q.ChatID) {
			continue
		}
		mine, err := l.chatMessages(ctx, c, q, limit+1)
		if err != nil {
			return nil, time.Time{}, err
		}
		kept = append(kept, mine...)
		sort.SliceStable(kept, func(i, j int) bool { return kept[i].at.Before(kept[j].at) })
		kept = kept[:min(len(kept), limit+1)]
	}
	if len(kept) > limit {
		next = kept[limit].at
		page := kept[:limit]
		for len(page) > 0 && page[len(page)-1].at.Equal(next) {
			page = page[:len(page)-1]
		}
		if len(page) == 0 {
			// More than limit at one instant: give them, move past it.
			page, next = kept[:limit], next.Add(time.Nanosecond)
		}
		kept = page
	}
	out := make([]proto.ChatMessageEntry, len(kept))
	for i, k := range kept {
		out[i] = k.e
	}
	return out, next, nil
}

// orderSlack: a transcript is nearly, not strictly, in time order (a
// prompt queued mid-turn is written later than it is stamped), so its scan
// stops only this far past the range.
const orderSlack = 2 * time.Minute

// chatMessages reads one chat's earliest messages in range, at most max.
func (l *Lister) chatMessages(ctx context.Context, c proto.Chat, q MessagesQuery, max int) ([]timedEntry, error) {
	path, ok := l.Src.TranscriptPath(c.ProjectID, c.SessionID)
	if !ok {
		return nil, nil
	}
	// Written to last before the range: nothing in it. (A file copied with
	// its old mtime but newer content would be skipped; Reck never does.)
	st, err := os.Stat(path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return nil, nil
	case err != nil:
		return nil, err
	case st.ModTime().Before(q.From):
		return nil, nil
	}
	var mine []timedEntry
	err = scanMessages(path, func(m proto.ChatMessage) bool {
		if ctx.Err() != nil {
			return false
		}
		at, err := time.Parse(time.RFC3339Nano, m.At)
		switch {
		case err != nil:
			return true
		case !at.Before(q.To.Add(orderSlack)):
			return false // the rest is later still
		case at.Before(q.From), !at.Before(q.To), q.Role != "" && m.Role != q.Role:
			return true
		}
		m.At = at.UTC().Format(time.RFC3339Nano)
		m.Text = cutRunes(m.Text, maxMessageRunes)
		mine = append(mine, timedEntry{at: at, e: proto.ChatMessageEntry{ChatMessage: m, ChatID: c.ID,
			ProjectID: c.ProjectID, ProjectName: c.ProjectName, ChatName: c.Name, PaneID: c.PaneID}})
		return len(mine) < max
	})
	if err == nil {
		err = ctx.Err()
	}
	return mine, err
}

func cutRunes(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}
