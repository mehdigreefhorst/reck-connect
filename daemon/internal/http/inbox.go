package http

import (
	"encoding/json"
	"errors"
	"log/slog"
	"math"
	nethttp "net/http"
	"strconv"
	"strings"

	"github.com/go-chi/chi/v5"

	"github.com/rudie-verweij/reck-connect/daemon/internal/chats"
	"github.com/rudie-verweij/reck-connect/daemon/internal/inbox"
	"github.com/rudie-verweij/reck-connect/proto"
)

// maxInboxPost fits a full 32 KiB body with its JSON escaping and the
// other fields.
const maxInboxPost = 3*inbox.MaxBody + 8<<10

// isInboxPostPath matches /inbox/{name} exactly. It is exempt from the
// daemon bearer: senders hold a sender key, which the handler checks.
func isInboxPostPath(p string) bool {
	rest, ok := strings.CutPrefix(p, "/inbox/")
	return ok && rest != "" && !strings.Contains(rest, "/")
}

// handleInboxPost serves POST /inbox/{name} and POST /inbox/@<session id>
// (or @p:<pane id> for a Codex chat). The contract is
// docs/reference/inbox.md.
func (s *Server) handleInboxPost(w nethttp.ResponseWriter, r *nethttp.Request) {
	if !isLoopbackAddr(r.RemoteAddr) {
		nethttp.Error(w, "inboxes take posts from this machine only", nethttp.StatusForbidden)
		return
	}
	if s.Inbox == nil {
		nethttp.Error(w, "inboxes are not available on this daemon", nethttp.StatusServiceUnavailable)
		return
	}
	key, _ := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if key == "" {
		nethttp.Error(w, inbox.ErrUnauthorized.Error(), nethttp.StatusUnauthorized)
		return
	}
	var req proto.InboxPostRequest
	r.Body = nethttp.MaxBytesReader(w, r.Body, maxInboxPost)
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil {
		nethttp.Error(w, "the body is not a valid message: "+err.Error(), nethttp.StatusBadRequest)
		return
	}
	target := s.inboxTarget(chi.URLParam(r, "name"))
	res, err := s.Inbox.Post(target, key, req)
	var fe *inbox.FieldError
	var rl *inbox.RateLimitError
	switch {
	case err == nil:
	case errors.Is(err, inbox.ErrUnauthorized):
		nethttp.Error(w, err.Error(), nethttp.StatusUnauthorized)
		return
	case errors.Is(err, inbox.ErrPaused):
		nethttp.Error(w, err.Error(), nethttp.StatusLocked)
		return
	case errors.As(err, &fe):
		nethttp.Error(w, err.Error(), nethttp.StatusBadRequest)
		return
	case errors.As(err, &rl):
		w.Header().Set("Retry-After", strconv.Itoa(int(math.Ceil(rl.RetryAfter.Seconds()))))
		nethttp.Error(w, err.Error(), nethttp.StatusTooManyRequests)
		return
	default:
		slog.Error("inbox: post failed", "err", err, "inbox", target)
		nethttp.Error(w, "the message could not be stored; try again", nethttp.StatusInternalServerError)
		return
	}
	status := nethttp.StatusAccepted
	if res.Duplicate {
		status = nethttp.StatusOK
	} else {
		slog.Info("inbox: message accepted", "inbox", target, "message", res.ID, "from", req.From)
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(proto.InboxPostResponse{ID: res.ID, Duplicate: res.Duplicate})
}

// inboxTarget turns the URL's name into the store's: a named inbox as
// is, a personal one as Personal(chat id). A personal inbox of a chat that
// does not exist becomes a name no key matches, so it answers like an
// unknown inbox.
func (s *Server) inboxTarget(name string) string {
	addr, personal := strings.CutPrefix(name, "@")
	if !personal {
		return name
	}
	list, err := s.chatLister().List(chats.Filter{})
	if err != nil {
		slog.Warn("inbox: listing chats failed", "err", err)
		return "@"
	}
	pane, byPane := strings.CutPrefix(addr, "p:")
	for _, c := range list {
		if (!byPane && addr != "" && c.SessionID == addr) || (byPane && pane != "" && c.PaneID == pane && c.Kind == proto.PaneKindCodex) {
			return inbox.Personal(c.ID)
		}
	}
	return "@"
}
