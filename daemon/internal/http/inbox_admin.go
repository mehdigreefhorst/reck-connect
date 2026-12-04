package http

// The Inbox view's routes, behind the daemon bearer: the user's own view
// of every inbox, so orchestrator ownership does not apply here. Inbox
// names travel in the query or body, not the path: a personal inbox's
// name holds a chat id, which contains "|".

import (
	nethttp "net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/rudie-verweij/reck-connect/daemon/internal/chats"
	"github.com/rudie-verweij/reck-connect/daemon/internal/inbox"
	"github.com/rudie-verweij/reck-connect/proto"
)

const (
	defaultInboxLog = 50
	maxInboxLog     = 200
	// allMessages counts an inbox's log; the log is small enough to scan.
	allMessages = 1 << 30
)

// inboxStore answers 503 when the daemon has no inbox store.
func (s *Server) inboxStore(w nethttp.ResponseWriter) (*inbox.Store, bool) {
	if s.Inbox == nil {
		nethttp.Error(w, "inboxes are not available on this daemon", nethttp.StatusServiceUnavailable)
		return nil, false
	}
	return s.Inbox, true
}

// chatNames maps this daemon's chat ids to "project / chat".
func (s *Server) chatNames() map[string]string {
	names := map[string]string{}
	list, err := s.chatLister().List(chats.Filter{})
	if err != nil {
		return names
	}
	for _, c := range list {
		names[c.ID] = c.ProjectName + " / " + c.Name
	}
	return names
}

// subscribersOf is an inbox's subscribers: a named one's list, or the
// chat a personal inbox belongs to.
func subscribersOf(st *inbox.Store, name string) ([]string, bool) {
	if inbox.IsPersonal(name) {
		return []string{strings.TrimPrefix(name, "@")}, true
	}
	in := st.Inbox(name)
	if in == nil {
		return nil, false
	}
	return in.Subscribers, true
}

func readSeq(id string) int {
	n, _ := strconv.Atoi(strings.TrimPrefix(id, "inb-"))
	return n
}

func (s *Server) handleInboxesList(w nethttp.ResponseWriter, _ *nethttp.Request) {
	st, ok := s.inboxStore(w)
	if !ok {
		return
	}
	names := s.chatNames()
	out := proto.InboxesResponse{Inboxes: []proto.InboxInfo{}}
	for _, name := range append(st.Names(), st.PersonalInboxes()...) {
		subs, _ := subscribersOf(st, name)
		msgs := st.Messages(name, allMessages)
		info := proto.InboxInfo{Name: name, Personal: inbox.IsPersonal(name), Messages: len(msgs),
			Subscribers: []proto.InboxSubscriber{}}
		if in := st.Inbox(name); in != nil {
			info.Paused, info.Owner = in.Paused, in.Owner
		}
		if len(msgs) > 0 {
			last := wireMessage(msgs[0])
			info.Last = &last
		}
		for _, c := range subs {
			read := st.ReadUpTo(c, name)
			sub := proto.InboxSubscriber{ChatID: c, Name: names[c], Permission: string(st.Permission(c))}
			if read > 0 {
				sub.ReadUpTo = "inb-" + strconv.Itoa(read)
			}
			for _, m := range msgs {
				if readSeq(m.ID) > read {
					sub.Unread++
				}
			}
			info.Subscribers = append(info.Subscribers, sub)
		}
		out.Inboxes = append(out.Inboxes, info)
	}
	writeJSON(w, out)
}

func (s *Server) handleInboxMessages(w nethttp.ResponseWriter, r *nethttp.Request) {
	st, ok := s.inboxStore(w)
	if !ok {
		return
	}
	name := r.URL.Query().Get("inbox")
	subs, ok := subscribersOf(st, name)
	if !ok {
		nethttp.Error(w, "no inbox by that name", nethttp.StatusNotFound)
		return
	}
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	if limit <= 0 {
		limit = defaultInboxLog
	}
	out := proto.InboxMessagesResponse{Entries: []proto.InboxLogEntry{}}
	for _, m := range st.Messages(name, min(limit, maxInboxLog)) {
		e := proto.InboxLogEntry{Message: wireMessage(m), ReadBy: []string{}, UnreadBy: []string{}}
		for _, c := range subs {
			if st.ReadUpTo(c, name) >= readSeq(m.ID) {
				e.ReadBy = append(e.ReadBy, c)
			} else {
				e.UnreadBy = append(e.UnreadBy, c)
			}
		}
		out.Entries = append(out.Entries, e)
	}
	writeJSON(w, out)
}

// handleInboxSubscription serves POST /inboxes/subscribe and
// /inboxes/unsubscribe. A chat is subscribed only if it exists here; one
// that is gone can still be unsubscribed.
func (s *Server) handleInboxSubscription(subscribe bool) nethttp.HandlerFunc {
	return func(w nethttp.ResponseWriter, r *nethttp.Request) {
		st, ok := s.inboxStore(w)
		if !ok {
			return
		}
		var req proto.InboxSubscribeRequest
		if err := decodeJSONBody(w, r, maxJSONBody, &req); err != nil {
			return
		}
		in := st.Inbox(req.Inbox)
		if in == nil {
			nethttp.Error(w, "no inbox by that name", nethttp.StatusNotFound)
			return
		}
		var err error
		if subscribe {
			if _, ferr := s.chatLister().Find(req.ChatID); ferr != nil {
				writeChatError(w, ferr)
				return
			}
			err = st.Subscribe(req.Inbox, req.ChatID)
		} else {
			if !slices.Contains(in.Subscribers, req.ChatID) {
				nethttp.Error(w, "that chat does not get this inbox", nethttp.StatusNotFound)
				return
			}
			err = st.Unsubscribe(req.Inbox, req.ChatID)
		}
		if err != nil {
			nethttp.Error(w, err.Error(), nethttp.StatusInternalServerError)
			return
		}
		w.WriteHeader(nethttp.StatusNoContent)
	}
}

func (s *Server) handleInboxPermission(w nethttp.ResponseWriter, r *nethttp.Request) {
	st, ok := s.inboxStore(w)
	if !ok {
		return
	}
	var req proto.InboxPermissionRequest
	if err := decodeJSONBody(w, r, maxJSONBody, &req); err != nil {
		return
	}
	if _, _, _, _, err := chats.ParseID(req.ChatID); err != nil {
		writeChatError(w, err)
		return
	}
	if err := st.SetPermission(req.ChatID, inbox.Permission(req.Mode)); err != nil {
		status := nethttp.StatusInternalServerError
		if req.Mode != string(inbox.PermissionAsk) && req.Mode != string(inbox.PermissionAct) {
			status = nethttp.StatusBadRequest
		}
		nethttp.Error(w, err.Error(), status)
		return
	}
	w.WriteHeader(nethttp.StatusNoContent)
}
