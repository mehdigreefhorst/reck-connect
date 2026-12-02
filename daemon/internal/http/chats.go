package http

// Chat routes: a daemon's Claude and Codex conversations as one list.
// Served by every daemon, station and local alike; the orchestrator and
// the satellite's Orchestrate view read them.

import (
	"errors"
	nethttp "net/http"
	"regexp"
	"strconv"
	"strings"

	"github.com/go-chi/chi/v5"

	"github.com/rudie-verweij/reck-connect/daemon/internal/chats"
	"github.com/rudie-verweij/reck-connect/daemon/internal/pty"
	"github.com/rudie-verweij/reck-connect/proto"
)

// machineID is this daemon's name in chat ids.
func (s *Server) machineID() string {
	if s.Machine != "" {
		return s.Machine
	}
	return "station"
}

func (s *Server) chatLister() *chats.Lister {
	return chats.NewManagerLister(s.Manager, s.machineID())
}

func parseChatStates(raw string) ([]proto.ChatState, bool) {
	if raw == "" {
		return nil, true
	}
	var out []proto.ChatState
	for _, part := range strings.Split(raw, ",") {
		switch st := proto.ChatState(strings.TrimSpace(part)); st {
		case proto.ChatStateRunning, proto.ChatStateAsleep, proto.ChatStateClosed:
			out = append(out, st)
		default:
			return nil, false
		}
	}
	return out, true
}

// handleChats serves GET /chats?project_id=&state=a,b&awake=1.
func (s *Server) handleChats(w nethttp.ResponseWriter, r *nethttp.Request) {
	q := r.URL.Query()
	states, ok := parseChatStates(q.Get("state"))
	if !ok {
		nethttp.Error(w, "state must be a comma list of running, asleep, closed", nethttp.StatusBadRequest)
		return
	}
	list, err := s.chatLister().List(chats.Filter{
		ProjectID: q.Get("project_id"),
		States:    states,
		AwakeOnly: q.Get("awake") == "1",
	})
	if err != nil {
		nethttp.Error(w, err.Error(), nethttp.StatusInternalServerError)
		return
	}
	if list == nil {
		list = []proto.Chat{}
	}
	writeJSON(w, proto.ChatsListResponse{Chats: list})
}

const (
	defaultChatReadMessages = 20
	maxChatReadMessages     = 100
	chatTerminalTailBytes   = 8192
)

// ansiRe matches the escape sequences a terminal replay carries, so the
// text handed to a model is the visible characters only.
var ansiRe = regexp.MustCompile(`\x1b\[[0-9;?<=>]*[ -/]*[@-~]|\x1b\][^\x07\x1b]*(?:\x07|\x1b\\)|\x1b[@-Z\\-_]|[\x00-\x08\x0b\x0c\x0e-\x1f]`)

func stripTerminal(b []byte) string {
	return strings.TrimSpace(ansiRe.ReplaceAllString(strings.ReplaceAll(string(b), "\r\n", "\n"), ""))
}

// findChat resolves ?chat= and writes the error response itself when the
// id is malformed (400), names another machine (400) or is unknown (404).
func (s *Server) findChat(w nethttp.ResponseWriter, chatID string) (proto.Chat, bool) {
	c, err := s.chatLister().Find(chatID)
	switch {
	case err == nil:
		return c, true
	case errors.Is(err, chats.ErrNotFound):
		nethttp.Error(w, "chat not found", nethttp.StatusNotFound)
	case errors.Is(err, chats.ErrOtherMachine):
		nethttp.Error(w, "chat belongs to another machine", nethttp.StatusBadRequest)
	default:
		nethttp.Error(w, "malformed chat id", nethttp.StatusBadRequest)
	}
	return proto.Chat{}, false
}

// handleChatRead serves GET /chats/read?chat=<id>&messages=<n>.
func (s *Server) handleChatRead(w nethttp.ResponseWriter, r *nethttp.Request) {
	q := r.URL.Query()
	n := defaultChatReadMessages
	if raw := q.Get("messages"); raw != "" {
		parsed, err := strconv.Atoi(raw)
		if err != nil || parsed < 1 {
			nethttp.Error(w, "messages must be a positive integer", nethttp.StatusBadRequest)
			return
		}
		n = min(parsed, maxChatReadMessages)
	}
	chat, ok := s.findChat(w, q.Get("chat"))
	if !ok {
		return
	}
	out := proto.ChatReadResponse{Chat: chat, Messages: []proto.ChatMessage{}}
	if chat.Kind == proto.PaneKindClaude && chat.SessionID != "" {
		if path, found := s.Manager.TranscriptPath(chat.ProjectID, chat.SessionID); found {
			msgs, err := chats.ReadMessages(path, n)
			if err != nil {
				nethttp.Error(w, err.Error(), nethttp.StatusInternalServerError)
				return
			}
			out.Messages = msgs
		}
	}
	if chat.State == proto.ChatStateRunning && chat.PaneID != "" {
		if pane, found := s.Manager.PaneByID(chat.PaneID); found {
			out.Terminal = stripTerminal(pane.ReplayTail(chatTerminalTailBytes))
		}
	}
	writeJSON(w, out)
}

// handleChatSearch serves GET /chats/search?q=<text>&limit=<n>.
func (s *Server) handleChatSearch(w nethttp.ResponseWriter, r *nethttp.Request) {
	q := r.URL.Query()
	limit := 0
	if raw := q.Get("limit"); raw != "" {
		parsed, err := strconv.Atoi(raw)
		if err != nil || parsed < 1 {
			nethttp.Error(w, "limit must be a positive integer", nethttp.StatusBadRequest)
			return
		}
		limit = parsed
	}
	if strings.TrimSpace(q.Get("q")) == "" {
		nethttp.Error(w, "q is required", nethttp.StatusBadRequest)
		return
	}
	hits, truncated, err := s.chatLister().Search(q.Get("q"), limit)
	if err != nil {
		nethttp.Error(w, err.Error(), nethttp.StatusInternalServerError)
		return
	}
	writeJSON(w, proto.ChatSearchResponse{Hits: hits, Truncated: truncated})
}

// handleChatReports serves GET /chats/reports?after=<seq>.
func (s *Server) handleChatReports(w nethttp.ResponseWriter, r *nethttp.Request) {
	after := uint64(0)
	if raw := r.URL.Query().Get("after"); raw != "" {
		n, err := strconv.ParseUint(raw, 10, 64)
		if err != nil {
			nethttp.Error(w, "after must be a non-negative integer", nethttp.StatusBadRequest)
			return
		}
		after = n
	}
	if s.Reports == nil {
		writeJSON(w, proto.ChatReportsResponse{Reports: []proto.ChatReport{}})
		return
	}
	writeJSON(w, proto.ChatReportsResponse{Epoch: s.Reports.Epoch(), Reports: s.Reports.After(after)})
}

// handlePaneReportBack serves POST /panes/{pane_id}/report-back.
func (s *Server) handlePaneReportBack(w nethttp.ResponseWriter, r *nethttp.Request) {
	var req proto.ReportBackRequest
	if err := decodeJSONBody(w, r, maxJSONBody, &req); err != nil {
		return
	}
	if err := s.Manager.SetPaneReportBack(chi.URLParam(r, "pane_id"), req.ReportBack); err != nil {
		status := nethttp.StatusBadRequest
		if errors.Is(err, pty.ErrPaneNotFound) {
			status = nethttp.StatusNotFound
		}
		nethttp.Error(w, err.Error(), status)
		return
	}
	writeJSON(w, proto.ReportBackRequest{ReportBack: req.ReportBack})
}
