package http

// Orchestrator routes: start, find and reset the orchestrator chat. See
// daemon/internal/orchestrator.

import (
	"encoding/json"
	"io"
	nethttp "net/http"

	"nhooyr.io/websocket"

	"github.com/rudie-verweij/reck-connect/daemon/internal/orchestrator"
	"github.com/rudie-verweij/reck-connect/proto"
)

const maxPaneDimension = 1000

func (s *Server) orchestratorOr503(w nethttp.ResponseWriter) (*orchestrator.Controller, bool) {
	if s.Orchestrator == nil {
		nethttp.Error(w, "orchestrator unavailable on this daemon", nethttp.StatusServiceUnavailable)
		return nil, false
	}
	return s.Orchestrator, true
}

// handleOrchestratorOpen serves POST /orchestrator/open.
func (s *Server) handleOrchestratorOpen(w nethttp.ResponseWriter, r *nethttp.Request) {
	c, ok := s.orchestratorOr503(w)
	if !ok {
		return
	}
	var req proto.OrchestratorOpenRequest
	raw, err := io.ReadAll(nethttp.MaxBytesReader(w, r.Body, maxJSONBody))
	if err != nil {
		nethttp.Error(w, "body too large", nethttp.StatusRequestEntityTooLarge)
		return
	}
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &req); err != nil {
			nethttp.Error(w, "body must be JSON", nethttp.StatusBadRequest)
			return
		}
	}
	if req.Cols < 0 || req.Rows < 0 || req.Cols > maxPaneDimension || req.Rows > maxPaneDimension {
		nethttp.Error(w, "cols and rows must be between 0 and 1000", nethttp.StatusBadRequest)
		return
	}
	pane, err := c.Ensure(req.Cols, req.Rows)
	if err != nil {
		nethttp.Error(w, err.Error(), nethttp.StatusInternalServerError)
		return
	}
	writeJSON(w, proto.OrchestratorOpenResponse{ProjectID: orchestrator.ProjectID, PaneID: pane.ID})
}

// handleOrchestratorReset serves POST /orchestrator/reset.
func (s *Server) handleOrchestratorReset(w nethttp.ResponseWriter, r *nethttp.Request) {
	c, ok := s.orchestratorOr503(w)
	if !ok {
		return
	}
	if err := c.Reset(); err != nil {
		nethttp.Error(w, err.Error(), nethttp.StatusInternalServerError)
		return
	}
	writeJSON(w, map[string]any{})
}

// handleOrchestratorWS serves GET /ws/orchestrator: the channel a
// satellite keeps open to follow the Orchestrate view and to lend the
// daemon its reach to the other machine.
func (s *Server) handleOrchestratorWS(w nethttp.ResponseWriter, r *nethttp.Request) {
	c, ok := s.orchestratorOr503(w)
	if !ok {
		return
	}
	if !originAllowed(r) {
		nethttp.Error(w, "forbidden origin", nethttp.StatusForbidden)
		return
	}
	// The origin was checked above and the bearer by the auth middleware,
	// which requires the reck-bearer subprotocol on /ws/ paths; echo it.
	accept := &websocket.AcceptOptions{InsecureSkipVerify: true}
	if sp := WSSubprotocolFromRequest(r); sp != "" {
		accept.Subprotocols = []string{sp}
	}
	conn, err := websocket.Accept(w, r, accept)
	if err != nil {
		return
	}
	_ = c.Peers().Serve(r.Context(), conn)
}

// handleOrchestratorViewRemove serves POST /orchestrator/view/remove.
func (s *Server) handleOrchestratorViewRemove(w nethttp.ResponseWriter, r *nethttp.Request) {
	c, ok := s.orchestratorOr503(w)
	if !ok {
		return
	}
	var req proto.OrchViewRemoveRequest
	if err := decodeJSONBody(w, r, maxJSONBody, &req); err != nil {
		return
	}
	if req.ChatID == "" {
		nethttp.Error(w, "chat_id is required", nethttp.StatusBadRequest)
		return
	}
	c.View().Remove(req.ChatID)
	writeJSON(w, map[string]any{})
}

// orchestratorMCPPath is the orchestrator pane's tools endpoint. It is
// exempt from the daemon bearer in authMiddleware and authenticated by
// the orchestrator's own token instead.
const orchestratorMCPPath = "/orchestrator/mcp"

func (s *Server) handleOrchestratorMCP(w nethttp.ResponseWriter, r *nethttp.Request) {
	c, ok := s.orchestratorOr503(w)
	if !ok {
		return
	}
	c.MCPHandler().ServeHTTP(w, r)
}
