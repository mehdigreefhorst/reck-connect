package http

import (
	nethttp "net/http"
	"time"

	"github.com/rudie-verweij/reck-connect/proto"
)

// handleOrchestratorFront serves GET /orchestrator/front: the orchestrator
// in front in an app, and since when; 204 while no app has said (#283).
func (s *Server) handleOrchestratorFront(w nethttp.ResponseWriter, _ *nethttp.Request) {
	c, ok := s.orchestratorOr503(w)
	if !ok {
		return
	}
	f, ok := c.FrontNow()
	if !ok {
		w.WriteHeader(nethttp.StatusNoContent)
		return
	}
	writeJSON(w, proto.OrchestratorFront{ID: f.ID, Name: f.Name, IsMain: f.First, Since: f.Since.Format(time.RFC3339)})
}

// handleOrchestratorSetFront serves POST /orchestrator/{id}/front: an app
// switched to that orchestrator's tab.
func (s *Server) handleOrchestratorSetFront(w nethttp.ResponseWriter, r *nethttp.Request) {
	c, ok := s.orchestratorOr503(w)
	if !ok {
		return
	}
	id, ok := orchestratorIDParam(w, r)
	if !ok {
		return
	}
	if err := c.SetFront(id); err != nil {
		writeOrchestratorError(w, err)
		return
	}
	w.WriteHeader(nethttp.StatusNoContent)
}
