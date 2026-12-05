package http

import (
	nethttp "net/http"
	"slices"
	"strings"
	"unicode"

	"github.com/rudie-verweij/reck-connect/daemon/internal/inbox"
	"github.com/rudie-verweij/reck-connect/proto"
)

// maxSenderLabel matches the orchestrator's add_sender.
const maxSenderLabel = 100

// handleInboxSenderCreate serves POST /inboxes/senders: the user makes a
// sender key behind the daemon bearer. Unlike the orchestrator's add_sender
// it may grant every chat's personal inbox (any_chat), for a trusted local
// service that must reach whichever chat owns something (#264).
func (s *Server) handleInboxSenderCreate(w nethttp.ResponseWriter, r *nethttp.Request) {
	st, ok := s.inboxStore(w)
	if !ok {
		return
	}
	var req proto.InboxSenderRequest
	if err := decodeJSONBody(w, r, maxJSONBody, &req); err != nil {
		return
	}
	req.Label = strings.TrimSpace(req.Label)
	if req.Label == "" || len(req.Label) > maxSenderLabel || strings.IndexFunc(req.Label, unicode.IsControl) >= 0 {
		nethttp.Error(w, "label: required, one line, at most 100 bytes", nethttp.StatusBadRequest)
		return
	}
	var scopes []string
	for _, name := range req.Inboxes {
		if inbox.IsPersonal(name) {
			nethttp.Error(w, `inboxes are named inboxes; use "any_chat" for personal ones`, nethttp.StatusBadRequest)
			return
		}
		if st.Inbox(name) == nil {
			nethttp.Error(w, "no inbox is named "+name, nethttp.StatusNotFound)
			return
		}
		if !slices.Contains(scopes, name) {
			scopes = append(scopes, name)
		}
	}
	if req.AnyChat {
		scopes = append(scopes, inbox.PersonalAny)
	}
	if len(scopes) == 0 {
		nethttp.Error(w, `give "inboxes", "any_chat", or both`, nethttp.StatusBadRequest)
		return
	}
	key, snd, err := st.AddSender(req.Label, scopes)
	if err != nil {
		nethttp.Error(w, err.Error(), nethttp.StatusInternalServerError)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, proto.InboxSenderCreated{ID: snd.ID, Label: snd.Label, Scopes: snd.Scopes, Key: key})
}

// handleInboxSenderRevoke serves POST /inboxes/senders/revoke: the user
// revokes any key, whoever made it.
func (s *Server) handleInboxSenderRevoke(w nethttp.ResponseWriter, r *nethttp.Request) {
	st, ok := s.inboxStore(w)
	if !ok {
		return
	}
	var req proto.InboxSenderRevokeRequest
	if err := decodeJSONBody(w, r, maxJSONBody, &req); err != nil {
		return
	}
	if !slices.ContainsFunc(st.Senders(), func(snd inbox.Sender) bool { return snd.ID == req.ID }) {
		nethttp.Error(w, "no sender has that id", nethttp.StatusNotFound)
		return
	}
	if err := st.RevokeSender(req.ID); err != nil {
		// Only a concurrent revoke of the same key gets here.
		nethttp.Error(w, "no sender has that id", nethttp.StatusNotFound)
		return
	}
	w.WriteHeader(nethttp.StatusNoContent)
}
