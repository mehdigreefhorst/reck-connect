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

// summaryTarget resolves the chat a summaries request names: by chat id,
// or by its session or pane id (the app knows those without listing every
// chat).
func (s *Server) summaryTarget(w nethttp.ResponseWriter, chatID, sessionID, paneID string) (proto.Chat, bool) {
	if chatID != "" || (sessionID == "" && paneID == "") {
		return s.summaryChat(w, chatID)
	}
	list, err := s.chatLister().List(chats.Filter{})
	if err != nil {
		nethttp.Error(w, err.Error(), nethttp.StatusInternalServerError)
		return proto.Chat{}, false
	}
	for _, c := range list {
		if (sessionID != "" && c.SessionID == sessionID) || (sessionID == "" && c.PaneID == paneID) {
			return s.summaryChat(w, c.ID)
		}
	}
	if c, ok := s.hiddenSummaryChat(sessionID, paneID); ok {
		return c, true
	}
	nethttp.Error(w, "chat not found", nethttp.StatusNotFound)
	return proto.Chat{}, false
}

// hiddenSummaryChat finds the orchestrator's own chat (a hidden project,
// never in the chat list) by its session or pane: its summaries panel
// works like any other.
func (s *Server) hiddenSummaryChat(sessionID, paneID string) (proto.Chat, bool) {
	if s.Manager == nil {
		return proto.Chat{}, false
	}
	for _, id := range s.Manager.HiddenProjectIDs() {
		for _, p := range s.Manager.PanesInProject(id) {
			sid, _ := p.CurrentSession()
			if p.Kind != proto.PaneKindClaude || sid == "" {
				continue
			}
			if (sessionID != "" && sid == sessionID) || (sessionID == "" && p.ID == paneID) {
				return proto.Chat{ProjectID: id, SessionID: sid, PaneID: p.ID, Kind: proto.PaneKindClaude}, true
			}
		}
		if store := s.Manager.Sessions(); store != nil && sessionID != "" {
			if e, found, err := store.Get(id, sessionID); err == nil && found && (e.Kind == "" || e.Kind == proto.PaneKindClaude) {
				return proto.Chat{ProjectID: id, SessionID: sessionID, Kind: proto.PaneKindClaude}, true
			}
		}
	}
	return proto.Chat{}, false
}

// handleChatSummaries serves GET /chats/summaries?chat=|session=|pane=&before=&limit=.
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
	chat, ok := s.summaryTarget(w, q.Get("chat"), q.Get("session"), q.Get("pane"))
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
		nethttp.Error(w, "body must be {\"chat_id\" | \"session_id\" | \"pane_id\": \"…\"}", nethttp.StatusBadRequest)
		return
	}
	chat, ok := s.summaryTarget(w, req.ChatID, req.SessionID, req.PaneID)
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
