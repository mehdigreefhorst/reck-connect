package http

import (
	"errors"
	nethttp "net/http"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/rudie-verweij/reck-connect/daemon/internal/chats"
	"github.com/rudie-verweij/reck-connect/daemon/internal/pty"
	"github.com/rudie-verweij/reck-connect/proto"
)

// Continue for a resumed chat (phase 7 of
// docs/plans/chats-survive-daemon-restart.md). A pane that resumed a chat
// cut off mid-turn reports continue_offered; the satellite shows a
// one-click Continue. Nothing is typed until the user clicks it.

// handlePaneContinue answers the offer: it types pty.ContinuePrompt into
// the chat through the same path every sent message takes (waking a
// sleeping pane, waiting for the agent to come up). 409 when no offer is
// open (answered already, or the user typed); on any other failure the
// offer stays open so the user can try again.
func (s *Server) handlePaneContinue(w nethttp.ResponseWriter, r *nethttp.Request) {
	projectID := chi.URLParam(r, "id")
	paneID := chi.URLParam(r, "pane_id")
	pane, ok := s.Manager.GetPane(projectID, paneID)
	if !ok {
		nethttp.Error(w, "pane not found", nethttp.StatusNotFound)
		return
	}
	takenAt := time.Now()
	if !pane.TakeContinueOffer() {
		nethttp.Error(w, "this chat has no Continue to answer", nethttp.StatusConflict)
		return
	}
	queued, err := chats.SendToPane(s.Manager, pane, pty.ContinuePrompt, chats.SendOptions{ByUser: true})
	if err != nil {
		if nothingTyped(err) {
			pane.RestoreContinueOffer(takenAt)
		}
		writeChatError(w, err)
		return
	}
	writeJSON(w, proto.ContinueResponse{Queued: queued})
}

// handlePaneContinueDismiss drops the offer without sending anything.
func (s *Server) handlePaneContinueDismiss(w nethttp.ResponseWriter, r *nethttp.Request) {
	if err := s.Manager.DismissContinue(chi.URLParam(r, "id"), chi.URLParam(r, "pane_id")); err != nil {
		nethttp.Error(w, err.Error(), nethttp.StatusNotFound)
		return
	}
	w.WriteHeader(nethttp.StatusNoContent)
}

// nothingTyped reports a send that failed before anything reached the
// chat, so the offer can stay open. After a paste (the chat did not show
// it took the text) a second click would type it twice.
func nothingTyped(err error) bool {
	for _, e := range []error{chats.ErrChatNeedsUser, chats.ErrChatNotReady, chats.ErrChatBusy, chats.ErrCodexBusy, chats.ErrChatHasDraft} {
		if errors.Is(err, e) {
			return true
		}
	}
	return false
}
