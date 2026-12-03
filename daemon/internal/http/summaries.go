package http

import (
	"context"
	"encoding/json"
	"errors"
	nethttp "net/http"
	"strconv"
	"time"

	"github.com/rudie-verweij/reck-connect/daemon/internal/chats"
	"github.com/rudie-verweij/reck-connect/daemon/internal/summaries"
	"github.com/rudie-verweij/reck-connect/proto"
)

const (
	defaultSummariesPage = 20
	maxSummariesPage     = 50
)

// summaryChat finds a chat that can have summaries: 404 unknown, 400 for
// a chat that is not a Claude chat with a session.
func (s *Server) summaryChat(w nethttp.ResponseWriter, chatID string) (proto.Chat, bool) {
	if chatID == "" {
		nethttp.Error(w, "chat is required", nethttp.StatusBadRequest)
		return proto.Chat{}, false
	}
	chat, err := s.chatLister().Find(chatID)
	if err != nil {
		writeChatError(w, err)
		return proto.Chat{}, false
	}
	if chat.Kind != proto.PaneKindClaude || chat.SessionID == "" {
		nethttp.Error(w, "only claude chats have summaries", nethttp.StatusBadRequest)
		return proto.Chat{}, false
	}
	return chat, true
}

// handleChatSummaries serves GET /chats/summaries?chat=&before=&limit=.
func (s *Server) handleChatSummaries(w nethttp.ResponseWriter, r *nethttp.Request) {
	q := r.URL.Query()
	limit := defaultSummariesPage
	if raw := q.Get("limit"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 {
			nethttp.Error(w, "limit must be a positive integer", nethttp.StatusBadRequest)
			return
		}
		limit = min(n, maxSummariesPage)
	}
	var before time.Time
	if raw := q.Get("before"); raw != "" {
		t, err := time.Parse(time.RFC3339, raw)
		if err != nil {
			nethttp.Error(w, "before must be an RFC 3339 time", nethttp.StatusBadRequest)
			return
		}
		before = t
	}
	chat, ok := s.summaryChat(w, q.Get("chat"))
	if !ok {
		return
	}
	out := proto.ChatSummariesResponse{Summaries: []proto.ChatSummary{}}
	if s.Summaries != nil {
		list, err := s.Summaries.ListSummaries(chat.ProjectID, chat.SessionID, before, limit)
		if err != nil {
			nethttp.Error(w, err.Error(), nethttp.StatusInternalServerError)
			return
		}
		for _, e := range list {
			out.Summaries = append(out.Summaries, chats.SummaryWire(e))
		}
		out.Writing = s.Summaries.Busy(chat.ProjectID, chat.SessionID)
	}
	writeJSON(w, out)
}

// handleChatSummarizeNow serves POST /chats/summaries/now {chat_id}: 409
// while a summary of the chat is being written or the chat is unknown.
func (s *Server) handleChatSummarizeNow(w nethttp.ResponseWriter, r *nethttp.Request) {
	var req proto.ChatSummarizeNowRequest
	if err := json.NewDecoder(nethttp.MaxBytesReader(w, r.Body, 4096)).Decode(&req); err != nil {
		nethttp.Error(w, "body must be {\"chat_id\": \"…\"}", nethttp.StatusBadRequest)
		return
	}
	chat, ok := s.summaryChat(w, req.ChatID)
	if !ok {
		return
	}
	if s.Summaries == nil {
		nethttp.Error(w, "summaries are not available", nethttp.StatusServiceUnavailable)
		return
	}
	err := s.Summaries.SummariseNow(context.Background(), chat.ProjectID, chat.SessionID)
	switch {
	case err == nil:
		writeJSON(w, proto.ChatSummarizeNowResponse{Started: true})
	case errors.Is(err, summaries.ErrBusy):
		nethttp.Error(w, err.Error(), nethttp.StatusConflict)
	case errors.Is(err, summaries.ErrNoChat):
		nethttp.Error(w, "the chat is not known", nethttp.StatusConflict)
	case errors.Is(err, summaries.ErrNotSummarisable):
		nethttp.Error(w, err.Error(), nethttp.StatusBadRequest)
	default:
		nethttp.Error(w, err.Error(), nethttp.StatusInternalServerError)
	}
}
