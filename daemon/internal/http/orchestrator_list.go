package http

// The list of orchestrators: GET /orchestrator/list, POST
// /orchestrator/create, PATCH and DELETE /orchestrator/{id}.

import (
	"log/slog"
	nethttp "net/http"
	"strings"

	"github.com/go-chi/chi/v5"

	"github.com/rudie-verweij/reck-connect/daemon/internal/orchestrator"
	"github.com/rudie-verweij/reck-connect/proto"
)

func orchestratorInfoWire(i orchestrator.Info) proto.OrchestratorInfo {
	return proto.OrchestratorInfo{ID: i.ID, Name: i.Name, First: i.First, Closed: i.Closed, Hidden: i.Hidden, PaneID: i.PaneID,
		Stoplight: i.Stoplight, LastStartError: i.LastStartError}
}

func orchestratorListWire(c *orchestrator.Controller) proto.OrchestratorList {
	list := c.List()
	out := proto.OrchestratorList{Orchestrators: make([]proto.OrchestratorInfo, 0, len(list))}
	for _, i := range list {
		out.Orchestrators = append(out.Orchestrators, orchestratorInfoWire(i))
	}
	return out
}

// handleOrchestratorList serves GET /orchestrator/list.
func (s *Server) handleOrchestratorList(w nethttp.ResponseWriter, r *nethttp.Request) {
	c, ok := s.orchestratorOr503(w)
	if !ok {
		return
	}
	writeJSON(w, orchestratorListWire(c))
}

// handleOrchestratorCreate serves POST /orchestrator/create {name, notes}.
// The new orchestrator starts on the daemon's next round, or when opened.
// Notes, when given, become its own notes file (#283); they are checked
// before anything is created.
func (s *Server) handleOrchestratorCreate(w nethttp.ResponseWriter, r *nethttp.Request) {
	c, ok := s.orchestratorOr503(w)
	if !ok {
		return
	}
	var req proto.OrchestratorCreateRequest
	if err := decodeJSONBody(w, r, maxJSONBody, &req); err != nil {
		return
	}
	if err := orchestrator.ValidateNotes(req.Notes); err != nil {
		writeOrchestratorError(w, err)
		return
	}
	info, err := c.Create(req.Name)
	if err != nil {
		writeOrchestratorError(w, err)
		return
	}
	if strings.TrimSpace(req.Notes) != "" {
		if err := c.WriteNotes(info.ID, req.Notes); err != nil {
			// Take it away again: the app says "Not added", and a retry
			// must not leave two of the same session.
			slog.Warn("orchestrator: notes of a new orchestrator not written; removing it", "orchestrator", info.ID, "err", err)
			if rmErr := c.Remove(info.ID); rmErr != nil {
				slog.Error("orchestrator: could not remove it again", "orchestrator", info.ID, "err", rmErr)
			}
			writeOrchestratorError(w, err)
			return
		}
	}
	writeJSON(w, orchestratorInfoWire(info))
}

// handleOrchestratorRename serves PATCH /orchestrator/{id} {name}.
func (s *Server) handleOrchestratorRename(w nethttp.ResponseWriter, r *nethttp.Request) {
	c, ok := s.orchestratorOr503(w)
	if !ok {
		return
	}
	var req proto.OrchestratorNameRequest
	if err := decodeJSONBody(w, r, maxJSONBody, &req); err != nil {
		return
	}
	if err := c.Rename(chi.URLParam(r, "id"), req.Name); err != nil {
		writeOrchestratorError(w, err)
		return
	}
	writeJSON(w, orchestratorListWire(c))
}

// handleOrchestratorRemove serves DELETE /orchestrator/{id}: its pane
// closes (the conversation stays on disk), its credential stops working
// and it is not started again. The first orchestrator cannot be removed.
func (s *Server) handleOrchestratorRemove(w nethttp.ResponseWriter, r *nethttp.Request) {
	c, ok := s.orchestratorOr503(w)
	if !ok {
		return
	}
	if err := c.Remove(chi.URLParam(r, "id")); err != nil {
		writeOrchestratorError(w, err)
		return
	}
	writeJSON(w, orchestratorListWire(c))
}
