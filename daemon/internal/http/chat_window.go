package http

import (
	nethttp "net/http"
	"time"

	"github.com/rudie-verweij/reck-connect/daemon/internal/chats"
	"github.com/rudie-verweij/reck-connect/proto"
)

// handleChatWindow serves GET /chats/window?chat=|session=|pane=&since=&until=:
// a chat's text messages and send_message calls between two times
// (issue #281: the turn a report is about).
func (s *Server) handleChatWindow(w nethttp.ResponseWriter, r *nethttp.Request) {
	q := r.URL.Query()
	var bounds [2]time.Time
	for i, name := range []string{"since", "until"} {
		raw := q.Get(name)
		if raw == "" {
			continue
		}
		t, err := time.Parse(time.RFC3339, raw)
		if err != nil {
			nethttp.Error(w, name+" must be an RFC 3339 time", nethttp.StatusBadRequest)
			return
		}
		bounds[i] = t
	}
	chat, ok := s.summaryTarget(w, q.Get("chat"), q.Get("session"), q.Get("pane"))
	if !ok {
		return
	}
	out := proto.ChatWindowResponse{Messages: []proto.ChatMessage{}, Sends: []proto.ChatSendCall{}}
	if path, found := s.Manager.TranscriptPath(chat.ProjectID, chat.SessionID); found {
		win, err := chats.ReadWindow(path, bounds[0], bounds[1], chats.MaxWindowEntries)
		if err != nil {
			nethttp.Error(w, "could not read the transcript", nethttp.StatusInternalServerError)
			return
		}
		out = win
	}
	writeJSON(w, out)
}
