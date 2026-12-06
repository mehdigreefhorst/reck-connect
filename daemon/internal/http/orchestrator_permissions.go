package http

// One orchestrator's permissions, and closing and reopening it:
// GET and PUT /orchestrator/{id}/permissions, POST
// /orchestrator/{id}/close and /orchestrator/{id}/reopen.

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	nethttp "net/http"

	"github.com/go-chi/chi/v5"

	"github.com/rudie-verweij/reck-connect/daemon/internal/orchestrator"
	"github.com/rudie-verweij/reck-connect/proto"
)

// maxPermissionsBody fits the longest allow-list and instructions.
const maxPermissionsBody = 128 << 10

// orchestratorIDParam is the {id} of the route, when it can name an
// orchestrator. ok is false when a 404 has been written.
func orchestratorIDParam(w nethttp.ResponseWriter, r *nethttp.Request) (string, bool) {
	id := chi.URLParam(r, "id")
	if id == "" || !orchestrator.ValidID(id) {
		nethttp.Error(w, orchestrator.ErrUnknownOrchestrator.Error(), nethttp.StatusNotFound)
		return "", false
	}
	return id, true
}

// handleOrchestratorPermissionsGet serves GET /orchestrator/{id}/permissions.
func (s *Server) handleOrchestratorPermissionsGet(w nethttp.ResponseWriter, r *nethttp.Request) {
	c, ok := s.orchestratorOr503(w)
	if !ok {
		return
	}
	id, ok := orchestratorIDParam(w, r)
	if !ok {
		return
	}
	p, err := c.PermissionsOf(id)
	if err != nil {
		writeOrchestratorError(w, err)
		return
	}
	writeJSON(w, proto.OrchestratorPermissions(p))
}

// decodePermissions reads a permissions body strictly: unknown fields,
// wrong types and trailing data are refused; fields left out keep their
// defaults.
func decodePermissions(w nethttp.ResponseWriter, r *nethttp.Request) (orchestrator.Permissions, bool) {
	raw, err := io.ReadAll(nethttp.MaxBytesReader(w, r.Body, maxPermissionsBody))
	if err != nil {
		nethttp.Error(w, "body too large", nethttp.StatusRequestEntityTooLarge)
		return orchestrator.Permissions{}, false
	}
	body := proto.OrchestratorPermissions(orchestrator.DefaultPermissions())
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&body); err != nil {
		nethttp.Error(w, "permissions: "+err.Error(), nethttp.StatusBadRequest)
		return orchestrator.Permissions{}, false
	}
	if dec.More() {
		nethttp.Error(w, "permissions: trailing data", nethttp.StatusBadRequest)
		return orchestrator.Permissions{}, false
	}
	return orchestrator.Permissions(body), true
}

// handleOrchestratorPermissionsPut serves PUT /orchestrator/{id}/permissions
// and answers the stored permissions. The tool rules apply to the next
// call; launch preferences and instructions at the next start.
func (s *Server) handleOrchestratorPermissionsPut(w nethttp.ResponseWriter, r *nethttp.Request) {
	c, ok := s.orchestratorOr503(w)
	if !ok {
		return
	}
	id, ok := orchestratorIDParam(w, r)
	if !ok {
		return
	}
	if _, err := c.PermissionsOf(id); err != nil {
		writeOrchestratorError(w, err)
		return
	}
	p, ok := decodePermissions(w, r)
	if !ok {
		return
	}
	if err := c.SetPermissions(id, p); err != nil {
		writeOrchestratorError(w, err)
		return
	}
	stored, err := c.PermissionsOf(id)
	if err != nil {
		writeOrchestratorError(w, err)
		return
	}
	writeJSON(w, proto.OrchestratorPermissions(stored))
}

// handleOrchestratorClose serves POST /orchestrator/{id}/close: its pane
// stops, and it stays listed (closed) with its conversation, credential,
// view and permissions. The first cannot be closed.
func (s *Server) handleOrchestratorClose(w nethttp.ResponseWriter, r *nethttp.Request) {
	s.orchestratorListAction(w, r, func(c *orchestrator.Controller, id string) error { return c.Close(id) })
}

// handleOrchestratorReopen serves POST /orchestrator/{id}/reopen: a closed
// orchestrator may start again; POST /orchestrator/open starts it.
func (s *Server) handleOrchestratorReopen(w nethttp.ResponseWriter, r *nethttp.Request) {
	s.orchestratorListAction(w, r, func(c *orchestrator.Controller, id string) error { return c.Reopen(id) })
}

// handleOrchestratorHide serves POST /orchestrator/{id}/hide: its tab goes
// away and it keeps running (#283). 400 when it is the last one visible.
func (s *Server) handleOrchestratorHide(w nethttp.ResponseWriter, r *nethttp.Request) {
	s.orchestratorListAction(w, r, func(c *orchestrator.Controller, id string) error { return c.SetHidden(id, true) })
}

// handleOrchestratorShow serves POST /orchestrator/{id}/show.
func (s *Server) handleOrchestratorShow(w nethttp.ResponseWriter, r *nethttp.Request) {
	s.orchestratorListAction(w, r, func(c *orchestrator.Controller, id string) error { return c.SetHidden(id, false) })
}

func (s *Server) orchestratorListAction(w nethttp.ResponseWriter, r *nethttp.Request, act func(*orchestrator.Controller, string) error) {
	c, ok := s.orchestratorOr503(w)
	if !ok {
		return
	}
	id, ok := orchestratorIDParam(w, r)
	if !ok {
		return
	}
	if err := act(c, id); err != nil {
		writeOrchestratorError(w, err)
		return
	}
	writeJSON(w, orchestratorListWire(c))
}

// isOrchestratorClientError reports errors that are the request's fault.
func isOrchestratorClientError(err error) bool {
	return errors.Is(err, orchestrator.ErrFirstOrchestrator) || errors.Is(err, orchestrator.ErrInvalidName) ||
		errors.Is(err, orchestrator.ErrInvalidPermissions) || errors.Is(err, orchestrator.ErrInvalidNotes) ||
		errors.Is(err, orchestrator.ErrLastVisible)
}
