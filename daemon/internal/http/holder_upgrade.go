package http

import (
	"errors"
	nethttp "net/http"

	"github.com/rudie-verweij/reck-connect/daemon/internal/pty"
	"github.com/rudie-verweij/reck-connect/proto"
)

// handleHolderUpgradeSettings serves GET /settings/holder-upgrade: whether
// this daemon moves idle chats off old pane-holder builds, its limits, and
// whether it can here (phase 10 of docs/plans/chats-survive-daemon-restart.md).
func (s *Server) handleHolderUpgradeSettings(w nethttp.ResponseWriter, _ *nethttp.Request) {
	writeJSON(w, s.Manager.HolderUpgradeSettings())
}

// handleSetHolderUpgradeSettings serves PUT /settings/holder-upgrade: the
// fields present change, all or none (400 for a value out of range).
// Daemon bearer only, like every route here.
func (s *Server) handleSetHolderUpgradeSettings(w nethttp.ResponseWriter, r *nethttp.Request) {
	var req proto.HolderUpgradeSettingsUpdate
	if err := decodeJSONBody(w, r, maxJSONBody, &req); err != nil {
		return
	}
	got, err := s.Manager.UpdateHolderUpgradeSettings(req)
	if err != nil {
		status := nethttp.StatusInternalServerError
		if errors.Is(err, pty.ErrInvalidHolderUpgradeSettings) {
			status = nethttp.StatusBadRequest
		}
		nethttp.Error(w, err.Error(), status)
		return
	}
	writeJSON(w, got)
}
