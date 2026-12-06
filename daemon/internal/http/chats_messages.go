package http

import (
	"context"
	"errors"
	nethttp "net/http"
	"strconv"
	"time"

	"github.com/rudie-verweij/reck-connect/daemon/internal/chats"
	"github.com/rudie-verweij/reck-connect/daemon/internal/config"
	"github.com/rudie-verweij/reck-connect/daemon/internal/pty"
	"github.com/rudie-verweij/reck-connect/proto"
)

// handleChatMessages serves GET /chats/messages (#289): the user and
// assistant messages of every chat in [from, to), oldest first, for a
// caller such as CyborgStudio's MCP server. Read-only; it exposes chat
// content, so it sits behind the daemon token like /chats/read.
//
// Query: from (RFC3339, required), to (default now), project, chat,
// role (user|assistant), limit (default 500, at most 2000).
func (s *Server) handleChatMessages(w nethttp.ResponseWriter, r *nethttp.Request) {
	q, err := s.parseMessagesQuery(r)
	if err != nil {
		nethttp.Error(w, err.Error(), nethttp.StatusBadRequest)
		return
	}
	// The server's write timeout does not cancel the request's context:
	// this does, so a long read ends instead of running on unseen.
	ctx, cancel := context.WithTimeout(r.Context(), messagesTimeout)
	defer cancel()
	msgs, next, err := s.chatLister().MessagesBetween(ctx, q)
	if err != nil {
		if ctx.Err() != nil {
			nethttp.Error(w, "reading the chats took too long; ask for a shorter range", nethttp.StatusServiceUnavailable)
			return
		}
		writeChatError(w, err)
		return
	}
	out := proto.ChatMessagesResponse{Messages: msgs, Truncated: !next.IsZero()}
	if out.Truncated {
		out.NextFrom = next.UTC().Format(time.RFC3339Nano)
	}
	writeJSON(w, out)
}

// messagesTimeout bounds one read, below the server's 45 s write timeout.
var messagesTimeout = 30 * time.Second

func (s *Server) parseMessagesQuery(r *nethttp.Request) (chats.MessagesQuery, error) {
	v := r.URL.Query()
	var q chats.MessagesQuery
	var err error
	if q.From, err = time.Parse(time.RFC3339Nano, v.Get("from")); err != nil {
		return q, errors.New("from is required, as RFC3339 (2026-12-06T09:00:00Z)")
	}
	q.To = time.Now()
	if raw := v.Get("to"); raw != "" {
		if q.To, err = time.Parse(time.RFC3339Nano, raw); err != nil {
			return q, errors.New("to must be RFC3339")
		}
	}
	switch {
	case !q.From.Before(q.To):
		return q, errors.New("from must be before to")
	case q.To.Sub(q.From) > chats.MaxMessagesRange:
		return q, errors.New("the range is at most 31 days")
	}
	if p := v.Get("project"); p != "" {
		if config.ValidateProjectID(p) != nil || pty.IsHiddenProjectID(p) {
			return q, errors.New("project is not a project id")
		}
		q.ProjectID = p
	}
	if c := v.Get("chat"); c != "" {
		machine, _, _, _, err := chats.ParseID(c)
		if err != nil || machine != s.machineID() {
			return q, errors.New("chat is not a chat id of this machine")
		}
		q.ChatID = c
	}
	switch role := v.Get("role"); role {
	case "", "user", "assistant":
		q.Role = role
	default:
		return q, errors.New("role is user or assistant")
	}
	if raw := v.Get("limit"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 {
			return q, errors.New("limit must be a positive integer")
		}
		q.Limit = n
	}
	return q, nil
}
