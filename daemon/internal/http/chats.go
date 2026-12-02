package http

// Chat routes: a daemon's Claude and Codex conversations as one list.
// Served by every daemon, station and local alike; the orchestrator and
// the satellite's Orchestrate view read them.

import (
	nethttp "net/http"
	"strings"

	"github.com/rudie-verweij/reck-connect/daemon/internal/chats"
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
