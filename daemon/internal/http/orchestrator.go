package http

// Orchestrator routes: start, find and reset the orchestrator chat. See
// daemon/internal/orchestrator.

import (
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	nethttp "net/http"
	"path/filepath"

	"nhooyr.io/websocket"

	"github.com/rudie-verweij/reck-connect/daemon/internal/artifacts"
	"github.com/rudie-verweij/reck-connect/daemon/internal/orchestrator"
	"github.com/rudie-verweij/reck-connect/daemon/internal/summaries"
	"github.com/rudie-verweij/reck-connect/proto"
)

const maxPaneDimension = 1000

// maxOrchSettingsBody fits a prompt of orchestrator.MaxPromptChars
// characters even when every one is a 4-byte, JSON-escaped character.
const maxOrchSettingsBody = 256 << 10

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
	id := orchestratorIDOrFirst(req.Orchestrator)
	if !orchestrator.ValidID(id) {
		nethttp.Error(w, "orchestrator is not an orchestrator id", nethttp.StatusBadRequest)
		return
	}
	pane, err := c.EnsureFor(id, req.Cols, req.Rows, req.ExtraArgs)
	if errors.Is(err, orchestrator.ErrUnknownOrchestrator) {
		nethttp.Error(w, err.Error(), nethttp.StatusNotFound)
		return
	}
	if errors.Is(err, orchestrator.ErrStartBackoff) {
		nethttp.Error(w, err.Error(), nethttp.StatusServiceUnavailable)
		return
	}
	if errors.Is(err, orchestrator.ErrOrchestratorClosed) {
		nethttp.Error(w, err.Error(), nethttp.StatusConflict)
		return
	}
	if err != nil {
		nethttp.Error(w, err.Error(), nethttp.StatusInternalServerError)
		return
	}
	writeJSON(w, proto.OrchestratorOpenResponse{ProjectID: orchestrator.ProjectID, PaneID: pane.ID, Orchestrator: id})
}

func orchestratorIDOrFirst(id string) string {
	if id == "" {
		return orchestrator.FirstID
	}
	return id
}

// readOrchestratorTarget reads the optional {"orchestrator": id} body of
// reset and restart. ok is false when an answer has been written.
func readOrchestratorTarget(w nethttp.ResponseWriter, r *nethttp.Request) (string, bool) {
	raw, err := io.ReadAll(nethttp.MaxBytesReader(w, r.Body, maxJSONBody))
	if err != nil {
		nethttp.Error(w, "body too large", nethttp.StatusRequestEntityTooLarge)
		return "", false
	}
	var req proto.OrchestratorTarget
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &req); err != nil {
			nethttp.Error(w, "body must be JSON", nethttp.StatusBadRequest)
			return "", false
		}
	}
	if !orchestrator.ValidID(req.Orchestrator) {
		nethttp.Error(w, "orchestrator is not an orchestrator id", nethttp.StatusBadRequest)
		return "", false
	}
	return req.Orchestrator, true
}

// writeOrchestratorError answers a failed list operation.
func writeOrchestratorError(w nethttp.ResponseWriter, err error) {
	switch {
	case errors.Is(err, orchestrator.ErrUnknownOrchestrator):
		nethttp.Error(w, err.Error(), nethttp.StatusNotFound)
	case isOrchestratorClientError(err):
		nethttp.Error(w, err.Error(), nethttp.StatusBadRequest)
	case errors.Is(err, orchestrator.ErrOrchestratorClosed):
		nethttp.Error(w, err.Error(), nethttp.StatusConflict)
	default:
		nethttp.Error(w, err.Error(), nethttp.StatusInternalServerError)
	}
}

// handleOrchestratorReset serves POST /orchestrator/reset: the named
// orchestrator (the first when none is named) starts a new conversation.
func (s *Server) handleOrchestratorReset(w nethttp.ResponseWriter, r *nethttp.Request) {
	c, ok := s.orchestratorOr503(w)
	if !ok {
		return
	}
	id, ok := readOrchestratorTarget(w, r)
	if !ok {
		return
	}
	if err := c.ResetFor(orchestratorIDOrFirst(id)); err != nil {
		writeOrchestratorError(w, err)
		return
	}
	writeJSON(w, map[string]any{})
}

// handleOrchestratorRestart serves POST /orchestrator/restart: the pane
// of the named orchestrator, or of every one when none is named, closes
// and the conversation is kept, so the next start resumes it with the
// current settings.
func (s *Server) handleOrchestratorRestart(w nethttp.ResponseWriter, r *nethttp.Request) {
	c, ok := s.orchestratorOr503(w)
	if !ok {
		return
	}
	id, ok := readOrchestratorTarget(w, r)
	if !ok {
		return
	}
	var err error
	if id == "" {
		err = c.Restart()
	} else {
		err = c.RestartFor(id)
	}
	if err != nil {
		writeOrchestratorError(w, err)
		return
	}
	writeJSON(w, map[string]any{})
}

func (s *Server) orchestratorSettingsResponse(c *orchestrator.Controller) proto.OrchestratorSettings {
	st := c.Settings()
	out := proto.OrchestratorSettings{
		UsePaneDefaults: st.UsePaneDefaults,
		ExtraArgs:       st.ExtraArgs,
		Prompt:          st.Prompt,
		DefaultPrompt:   orchestrator.DefaultPrompt(),
		NotesPath:       filepath.Join(c.Folder(), "CLAUDE.md"),
		LastStartError:  c.LastStartError(),
		ChatStart:       st.ChatStart,
	}
	if out.ChatStart == nil {
		def := orchestrator.DefaultChatStart()
		out.ChatStart = &def
	}
	if s.SummarySettings != nil {
		wire := proto.SummariesSettings(s.SummarySettings.Get())
		out.Summaries = &wire
		out.SummariesRanges = make(map[string]proto.SettingRange, len(summaries.SettingRanges))
		for k, r := range summaries.SettingRanges {
			out.SummariesRanges[k] = proto.SettingRange{Min: r.Min, Max: r.Max}
		}
	}
	return out
}

// handleOrchestratorSettingsGet serves GET /orchestrator/settings.
func (s *Server) handleOrchestratorSettingsGet(w nethttp.ResponseWriter, r *nethttp.Request) {
	c, ok := s.orchestratorOr503(w)
	if !ok {
		return
	}
	writeJSON(w, s.orchestratorSettingsResponse(c))
}

// handleOrchestratorSettingsPut serves PUT /orchestrator/settings. The
// settings apply the next time the orchestrator starts.
func (s *Server) handleOrchestratorSettingsPut(w nethttp.ResponseWriter, r *nethttp.Request) {
	c, ok := s.orchestratorOr503(w)
	if !ok {
		return
	}
	var req proto.OrchestratorSettingsUpdate
	if err := decodeJSONBody(w, r, maxOrchSettingsBody, &req); err != nil {
		return
	}
	// The summaries group is checked first so a refused update changes
	// neither group.
	var sum *summaries.Settings
	if req.Summaries != nil {
		if s.SummarySettings == nil {
			nethttp.Error(w, "this daemon does not write summaries", nethttp.StatusBadRequest)
			return
		}
		v := summaries.Settings(*req.Summaries)
		if err := v.Validate(); err != nil {
			nethttp.Error(w, err.Error(), nethttp.StatusBadRequest)
			return
		}
		sum = &v
	}
	launch := orchestrator.Settings{UsePaneDefaults: req.UsePaneDefaults, ExtraArgs: req.ExtraArgs, Prompt: req.Prompt,
		ChatStart: req.ChatStart}
	if launch.ChatStart == nil {
		launch.ChatStart = c.Settings().ChatStart
	}
	if err := launch.Validate(c.Folder()); err != nil {
		nethttp.Error(w, err.Error(), nethttp.StatusBadRequest)
		return
	}
	// Both groups are valid: write the launch settings, then the summaries
	// limits; if the second write fails, the first is put back.
	prev := c.Settings()
	err := c.SetSettings(launch)
	if errors.Is(err, orchestrator.ErrInvalidSettings) {
		nethttp.Error(w, err.Error(), nethttp.StatusBadRequest)
		return
	}
	if err != nil {
		nethttp.Error(w, err.Error(), nethttp.StatusInternalServerError)
		return
	}
	if sum != nil {
		if err := s.SummarySettings.Set(*sum); err != nil {
			if rerr := c.SetSettings(prev); rerr != nil {
				slog.Error("orchestrator settings: could not restore launch settings after a failed save", "err", rerr)
			}
			nethttp.Error(w, "settings not saved: "+err.Error(), nethttp.StatusInternalServerError)
			return
		}
	}
	writeJSON(w, s.orchestratorSettingsResponse(c))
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
	if !orchestrator.ValidID(req.Orchestrator) {
		nethttp.Error(w, "orchestrator is not an orchestrator id", nethttp.StatusBadRequest)
		return
	}
	view := c.ViewFor(orchestratorIDOrFirst(req.Orchestrator))
	if view == nil {
		nethttp.Error(w, orchestrator.ErrUnknownOrchestrator.Error(), nethttp.StatusNotFound)
		return
	}
	view.Remove(req.ChatID)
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

// handleOrchestratorPanel serves PUT /orchestrator/panel: the app says
// which chats its side panel shows for an orchestrator.
func (s *Server) handleOrchestratorPanel(w nethttp.ResponseWriter, r *nethttp.Request) {
	c, ok := s.orchestratorOr503(w)
	if !ok {
		return
	}
	var req proto.OrchPanelRequest
	if err := decodeJSONBody(w, r, maxJSONBody, &req); err != nil {
		return
	}
	if !orchestrator.ValidID(req.Orchestrator) {
		nethttp.Error(w, "orchestrator is not an orchestrator id", nethttp.StatusBadRequest)
		return
	}
	if err := c.SetPanel(orchestratorIDOrFirst(req.Orchestrator), req.ChatIDs); err != nil {
		writeOrchestratorDBError(w, err)
		return
	}
	writeJSON(w, map[string]any{})
}

// handleOrchestratorArtifacts serves GET /orchestrator/artifacts
// ?orchestrator=<id>: its artifact strip, one query on reck.db.
func (s *Server) handleOrchestratorArtifacts(w nethttp.ResponseWriter, r *nethttp.Request) {
	c, ok := s.orchestratorOr503(w)
	if !ok {
		return
	}
	id := r.URL.Query().Get("orchestrator")
	if !orchestrator.ValidID(id) {
		nethttp.Error(w, "orchestrator is not an orchestrator id", nethttp.StatusBadRequest)
		return
	}
	limit := artifacts.DefaultMaxPerOrchestrator
	if s.ArtifactSettings != nil {
		limit = s.ArtifactSettings.Get().MaxPerOrchestrator
	}
	list, err := c.ArtifactStrip(orchestratorIDOrFirst(id), limit)
	if err != nil {
		writeOrchestratorDBError(w, err)
		return
	}
	writeJSON(w, proto.OrchArtifactsResponse{Artifacts: list})
}

func writeOrchestratorDBError(w nethttp.ResponseWriter, err error) {
	switch {
	case errors.Is(err, orchestrator.ErrNoDatabase):
		nethttp.Error(w, err.Error(), nethttp.StatusServiceUnavailable)
	case errors.Is(err, orchestrator.ErrUnknownOrchestrator):
		nethttp.Error(w, err.Error(), nethttp.StatusNotFound)
	default:
		slog.Warn("orchestrator: panel or strip failed", "err", err)
		nethttp.Error(w, "the orchestrator's panel could not be read or saved", nethttp.StatusInternalServerError)
	}
}
