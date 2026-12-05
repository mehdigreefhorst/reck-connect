package http

import (
	"errors"
	"log/slog"
	nethttp "net/http"

	"github.com/go-chi/chi/v5"

	"github.com/rudie-verweij/reck-connect/daemon/internal/holder"
	"github.com/rudie-verweij/reck-connect/daemon/internal/pty"
)

// handleStopPaneHolder serves POST /pane-holders/{pane_id}/stop: stop the
// holder of a chat the daemon left alone at boot (an incompatible holder,
// or one it could not reach or take back; /health lists them under
// pane_holders.incompatible and .unreachable). The chat and the jobs it
// started end; its conversation can then be resumed. Phase 6 of
// docs/plans/chats-survive-daemon-restart.md.
//
// Auth is the daemon bearer (authMiddleware). Holders this daemon runs a
// pane on are not stopped here: close the chat instead.
func (s *Server) handleStopPaneHolder(w nethttp.ResponseWriter, r *nethttp.Request) {
	id := chi.URLParam(r, "pane_id")
	if holder.ValidID(id) != nil {
		nethttp.Error(w, "invalid pane id", nethttp.StatusBadRequest)
		return
	}
	if s.Manager == nil {
		nethttp.Error(w, "no pane manager", nethttp.StatusServiceUnavailable)
		return
	}
	if err := s.Manager.StopHeldElsewhere(id); err != nil {
		if errors.Is(err, pty.ErrNoHeldHolder) {
			nethttp.Error(w, "no pane holder left alone for this pane", nethttp.StatusNotFound)
			return
		}
		if errors.Is(err, pty.ErrHolderStopInProgress) {
			nethttp.Error(w, "this pane holder is being stopped already", nethttp.StatusConflict)
			return
		}
		slog.Warn("pane holder: stop requested over HTTP failed", "pane_id", id, "err", err)
		nethttp.Error(w, "could not stop the pane holder", nethttp.StatusBadGateway)
		return
	}
	slog.Info("pane holder: stopped on request", "pane_id", id)
	writeJSON(w, map[string]any{"ok": true, "pane_id": id})
}
