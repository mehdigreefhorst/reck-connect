package http

import (
	"errors"
	"log/slog"
	nethttp "net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/rudie-verweij/reck-connect/daemon/internal/chats"
	"github.com/rudie-verweij/reck-connect/daemon/internal/delivery"
	"github.com/rudie-verweij/reck-connect/daemon/internal/inbox"
	"github.com/rudie-verweij/reck-connect/daemon/internal/pty"
	"github.com/rudie-verweij/reck-connect/proto"
)

// inboxPoll is how long one channel poll waits for a notice, below the
// server's write timeout.
const inboxPoll = 25 * time.Second

// isInboxChannelPath matches the Reck channel's routes,
// /panes/{id}/inbox/wait and /panes/{id}/inbox/read. Like agent-event they
// are authenticated by the pane's HMAC, not the daemon bearer.
func isInboxChannelPath(p string) bool {
	if !strings.HasPrefix(p, "/panes/") {
		return false
	}
	return strings.HasSuffix(p, "/inbox/wait") || strings.HasSuffix(p, "/inbox/read") || strings.HasSuffix(p, "/inbox/request")
}

// channelPane checks a channel request: from this machine, signed with the
// pane's secret. It writes the refusal and returns false when it fails.
func (s *Server) channelPane(w nethttp.ResponseWriter, r *nethttp.Request) (*pty.Pane, bool) {
	return s.channelPaneBody(w, r, nil)
}

// channelPaneBody is channelPane for a request with a body: the signature
// covers it.
func (s *Server) channelPaneBody(w nethttp.ResponseWriter, r *nethttp.Request, body []byte) (*pty.Pane, bool) {
	if !isLoopbackAddr(r.RemoteAddr) {
		nethttp.Error(w, "the inbox channel is for this machine only", nethttp.StatusForbidden)
		return nil, false
	}
	if s.Inbox == nil || s.InboxHub == nil {
		nethttp.Error(w, "inboxes are not available on this daemon", nethttp.StatusServiceUnavailable)
		return nil, false
	}
	return s.signedPane(w, r, body)
}

// signedPane checks a request from the Reck channel inside a pane: from
// this machine, and signed with the pane's secret over body. It writes
// the refusal and returns false when it fails.
func (s *Server) signedPane(w nethttp.ResponseWriter, r *nethttp.Request, body []byte) (*pty.Pane, bool) {
	if !isLoopbackAddr(r.RemoteAddr) {
		nethttp.Error(w, "the Reck channel is for this machine only", nethttp.StatusForbidden)
		return nil, false
	}
	pane, ok := s.Manager.PaneByID(chi.URLParam(r, "pane_id"))
	if !ok {
		nethttp.Error(w, "pane not found", nethttp.StatusNotFound)
		return nil, false
	}
	if pane.HookSecret == "" {
		// Signed with an empty key, anyone could forge it.
		nethttp.Error(w, "this pane has no hook secret", nethttp.StatusForbidden)
		return nil, false
	}
	err := VerifyHookSignature(s.hookNonceStore(), pane.HookSecret, r.Method, r.URL.Path, body,
		r.Header.Get(HookAuthHeaderSig), r.Header.Get(HookAuthHeaderTs), r.Header.Get(HookAuthHeaderNonce))
	if err != nil {
		var hae *HookAuthError
		if errors.Is(err, ErrHookDuplicate) {
			// The channel never spools: a nonce already used is a replay.
			nethttp.Error(w, "nonce already seen", nethttp.StatusUnauthorized)
		} else if errors.As(err, &hae) {
			nethttp.Error(w, hae.Reason, hae.Code)
		} else {
			nethttp.Error(w, "hook auth failed", nethttp.StatusUnauthorized)
		}
		return nil, false
	}
	return pane, true
}

// paneChatID is the chat id of what the pane runs now.
func (s *Server) paneChatID(p *pty.Pane) string {
	sid, _ := p.CurrentSession()
	return chats.MakeID(s.Machine, p.ProjectID, p.ID, sid)
}

// handleInboxWait serves POST /panes/{id}/inbox/wait: one long poll of
// the pane's Reck channel for notices.
func (s *Server) handleInboxWait(w nethttp.ResponseWriter, r *nethttp.Request) {
	pane, ok := s.channelPane(w, r)
	if !ok {
		return
	}
	got := s.InboxHub.Wait(r.Context(), pane.ID, inboxPoll)
	resp := proto.InboxWaitResponse{Notices: make([]proto.InboxNotice, len(got))}
	for i, n := range got {
		resp.Notices[i] = proto.InboxNotice{Content: n.Content, Meta: n.Meta}
	}
	writeJSON(w, resp)
}

// handleInboxRead serves POST /panes/{id}/inbox/read: the chat's unread
// messages, which are then marked read.
func (s *Server) handleInboxRead(w nethttp.ResponseWriter, r *nethttp.Request) {
	pane, ok := s.channelPane(w, r)
	if !ok {
		return
	}
	chatID := s.paneChatID(pane)
	pending := s.Inbox.Pending(chatID)
	if err := s.Inbox.MarkRead(chatID, pending); err != nil {
		slog.Error("inbox: mark read", "err", err, "chat", chatID)
		nethttp.Error(w, "the messages could not be marked read; try again", nethttp.StatusInternalServerError)
		return
	}
	resp := proto.InboxReadResponse{Messages: make([]proto.InboxMessage, len(pending)), Permission: string(s.Inbox.Permission(chatID))}
	for i, m := range pending {
		resp.Messages[i] = wireMessage(m)
	}
	writeJSON(w, resp)
}

func wireMessage(m inbox.Message) proto.InboxMessage {
	where := m.Inbox
	switch {
	case m.Sender == inbox.SenderReck && m.Status == delivery.RequestStatus:
		where = "request"
	case inbox.IsNote(m):
		where = "note"
	case m.Sender == inbox.SenderReck:
		where = "report"
	case inbox.IsPersonal(m.Inbox):
		where = "direct"
	}
	return proto.InboxMessage{ID: m.ID, Inbox: where, From: m.From, Title: m.Title, Body: m.Body, URL: m.URL,
		SenderChat: m.SenderChat, Status: m.Status, At: m.At.UTC().Format(time.RFC3339), TurnAt: rfc3339OrEmpty(m.TurnAt)}
}

func rfc3339OrEmpty(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339)
}
