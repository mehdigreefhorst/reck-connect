package http

import (
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	nethttp "net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/rudie-verweij/reck-connect/daemon/internal/artifacts"
	"github.com/rudie-verweij/reck-connect/daemon/internal/events"
	"github.com/rudie-verweij/reck-connect/daemon/internal/pty"
	"github.com/rudie-verweij/reck-connect/proto"
)

// The artifact strip: each Claude chat's published artifacts, shown as
// chips on its pane. The daemon picks them up from the chat's own tool
// calls (recordArtifactEvent), the chat can add or drop one through the
// Reck channel's tools (present, dismiss), and the app drops one when the
// user clicks its cross (remove).

// isArtifactChannelPath matches the Reck channel's artifact routes,
// /panes/{id}/artifacts/present and /panes/{id}/artifacts/dismiss. Like
// agent-event they are authenticated by the pane's HMAC, not the bearer.
func isArtifactChannelPath(p string) bool {
	if !strings.HasPrefix(p, "/panes/") {
		return false
	}
	return strings.HasSuffix(p, "/artifacts/present") || strings.HasSuffix(p, "/artifacts/dismiss")
}

// artifactMax is how many artifacts a chat keeps.
func (s *Server) artifactMax() int {
	if s.ArtifactSettings == nil {
		return artifacts.DefaultMaxPerChat
	}
	return s.ArtifactSettings.Get().MaxPerChat
}

// attachArtifacts fills each Claude pane's Artifacts from the store.
func (s *Server) attachArtifacts(projectID string, panes []proto.Pane) {
	if s.Artifacts == nil {
		return
	}
	for i := range panes {
		if panes[i].Kind != proto.PaneKindClaude || panes[i].SessionID == "" {
			continue
		}
		list, err := s.Artifacts.List(projectID, panes[i].SessionID, s.artifactMax())
		if err != nil {
			slog.Warn("artifacts: list failed", "pane", panes[i].ID, "err", err)
			continue
		}
		if len(list) > 0 {
			panes[i].Artifacts = list
		}
	}
}

// recordArtifactEvent applies what a finished tool call did to the chat's
// artifacts. Only a Claude chat's own post_tool events count.
//
// It is filed under the session the hook names, not the one the pane is
// in now: an event replayed after a /clear belongs to the old chat, and a
// `claude` run from the pane's shell signs with the pane's secret but is
// another chat. The pane's session is the fallback for a hook that names
// none.
func (s *Server) recordArtifactEvent(pane *pty.Pane, agent string, kind events.Kind, hookSession string, raw []byte, at time.Time) {
	if s.Artifacts == nil || agent != "claude-code" || kind != events.KindPostTool {
		return
	}
	change, ok := artifacts.Extract(raw)
	if !ok {
		return
	}
	paneSession, _ := pane.CurrentSession()
	sid := strings.TrimSpace(hookSession)
	if sid == "" {
		sid = paneSession
	}
	if sid == "" {
		return
	}
	var err error
	switch change.Op {
	case artifacts.OpUpsert:
		_, err = s.Artifacts.Upsert(pane.ProjectID, sid,
			proto.PaneArtifact{URL: change.URL, Title: change.Title, Slug: change.Slug}, s.artifactMax(), at)
	case artifacts.OpRemove:
		_, _, err = s.Artifacts.Remove(pane.ProjectID, sid, change.Ref, at)
	}
	if err != nil {
		slog.Warn("artifacts: recording a tool call failed", "pane", pane.ID, "err", err)
		return
	}
	slog.Info("artifacts: recorded", "pane", pane.ID, "op", change.Op, "url", change.URL,
		"session", sid, "on_this_pane", sid == paneSession)
}

// artifactChat is the Claude session a pane's artifacts are kept under.
// It writes the refusal and returns false when the pane has none.
func artifactChat(w nethttp.ResponseWriter, pane *pty.Pane) (string, bool) {
	sid, _ := pane.CurrentSession()
	if pane.Kind != proto.PaneKindClaude || sid == "" {
		nethttp.Error(w, "only a Claude chat has artifacts", nethttp.StatusConflict)
		return "", false
	}
	return sid, true
}

// artifactChannelRequest checks a channel artifact request and decodes its
// signed JSON body into v.
func (s *Server) artifactChannelRequest(w nethttp.ResponseWriter, r *nethttp.Request, v any) (*pty.Pane, string, bool) {
	if s.Artifacts == nil {
		nethttp.Error(w, "artifacts are not available on this daemon", nethttp.StatusServiceUnavailable)
		return nil, "", false
	}
	// Refused before a byte of the body is read; signedPane checks again.
	if !isLoopbackAddr(r.RemoteAddr) {
		nethttp.Error(w, "the Reck channel is for this machine only", nethttp.StatusForbidden)
		return nil, "", false
	}
	r.Body = nethttp.MaxBytesReader(w, r.Body, maxJSONBody)
	raw, err := io.ReadAll(r.Body)
	if err != nil {
		var tooLarge *nethttp.MaxBytesError
		if errors.As(err, &tooLarge) {
			nethttp.Error(w, "request body too large", nethttp.StatusRequestEntityTooLarge)
		} else {
			nethttp.Error(w, "the request body could not be read", nethttp.StatusBadRequest)
		}
		return nil, "", false
	}
	pane, ok := s.signedPane(w, r, raw)
	if !ok {
		return nil, "", false
	}
	if err := json.Unmarshal(raw, v); err != nil {
		nethttp.Error(w, "body must be JSON", nethttp.StatusBadRequest)
		return nil, "", false
	}
	sid, ok := artifactChat(w, pane)
	if !ok {
		return nil, "", false
	}
	return pane, sid, true
}

// handleArtifactPresent serves POST /panes/{id}/artifacts/present: the
// chat's present_artifact tool puts an artifact on its strip.
func (s *Server) handleArtifactPresent(w nethttp.ResponseWriter, r *nethttp.Request) {
	var req proto.ArtifactPresentRequest
	pane, sid, ok := s.artifactChannelRequest(w, r, &req)
	if !ok {
		return
	}
	u, ok := artifacts.NormalizeURL(req.URL)
	if !ok {
		nethttp.Error(w, "url must be an artifact link: https://claude.ai/artifact/<id>", nethttp.StatusBadRequest)
		return
	}
	title := ""
	if strings.TrimSpace(req.Title) != "" {
		title = artifacts.CleanTitle(req.Title)
	}
	list, err := s.Artifacts.Upsert(pane.ProjectID, sid, proto.PaneArtifact{URL: u, Title: title}, s.artifactMax(), time.Now())
	if err != nil {
		slog.Warn("artifacts: present failed", "pane", pane.ID, "err", err)
		nethttp.Error(w, "the artifact could not be saved", nethttp.StatusInternalServerError)
		return
	}
	writeJSON(w, proto.ArtifactsResponse{Artifacts: list})
}

// handleArtifactDismiss serves POST /panes/{id}/artifacts/dismiss: the
// chat's dismiss_artifact tool takes an artifact off its strip.
func (s *Server) handleArtifactDismiss(w nethttp.ResponseWriter, r *nethttp.Request) {
	var req proto.ArtifactRef
	pane, sid, ok := s.artifactChannelRequest(w, r, &req)
	if !ok {
		return
	}
	s.removeArtifact(w, pane, sid, req.Artifact)
}

// handleArtifactRemove serves POST
// /projects/{id}/panes/{pane_id}/artifacts/remove (behind the bearer):
// the user clicked a chip's cross.
func (s *Server) handleArtifactRemove(w nethttp.ResponseWriter, r *nethttp.Request) {
	if s.Artifacts == nil {
		nethttp.Error(w, "artifacts are not available on this daemon", nethttp.StatusServiceUnavailable)
		return
	}
	pane, ok := s.Manager.PaneByID(chi.URLParam(r, "pane_id"))
	if !ok || pane.ProjectID != chi.URLParam(r, "id") {
		nethttp.Error(w, "pane not found", nethttp.StatusNotFound)
		return
	}
	var req proto.ArtifactRef
	if err := decodeJSONBody(w, r, maxJSONBody, &req); err != nil {
		return
	}
	sid, ok := artifactChat(w, pane)
	if !ok {
		return
	}
	s.removeArtifact(w, pane, sid, req.Artifact)
}

func (s *Server) removeArtifact(w nethttp.ResponseWriter, pane *pty.Pane, sid, ref string) {
	if strings.TrimSpace(ref) == "" {
		nethttp.Error(w, "artifact is required: its link, slug or id", nethttp.StatusBadRequest)
		return
	}
	list, removed, err := s.Artifacts.Remove(pane.ProjectID, sid, ref, time.Now())
	if err != nil {
		slog.Warn("artifacts: remove failed", "pane", pane.ID, "err", err)
		nethttp.Error(w, "the artifact could not be removed", nethttp.StatusInternalServerError)
		return
	}
	if list == nil {
		list = []proto.PaneArtifact{}
	}
	writeJSON(w, proto.ArtifactsResponse{Artifacts: list, Removed: removed})
}

// handleArtifactSettings serves GET /settings/artifacts.
func (s *Server) handleArtifactSettings(w nethttp.ResponseWriter, _ *nethttp.Request) {
	if s.ArtifactSettings == nil {
		writeJSON(w, artifactSettingsWire(artifacts.DefaultSettings()))
		return
	}
	writeJSON(w, artifactSettingsWire(s.ArtifactSettings.Get()))
}

// attachChatArtifacts fills each Claude chat's Artifacts from the store,
// so the Orchestrate view can show them for chats of any project, and
// gather them on the orchestrator's strip.
func (s *Server) attachChatArtifacts(list []proto.Chat) {
	if s.Artifacts == nil {
		return
	}
	limit := s.artifactMax()
	for i := range list {
		c := &list[i]
		if c.Kind != proto.PaneKindClaude || c.SessionID == "" || c.State == proto.ChatStateClosed {
			continue
		}
		arts, err := s.Artifacts.List(c.ProjectID, c.SessionID, limit)
		if err != nil {
			slog.Warn("artifacts: list failed", "chat", c.ID, "err", err)
			continue
		}
		if len(arts) > 0 {
			c.Artifacts = arts
		}
	}
}

// handleSetArtifactSettings serves PUT /settings/artifacts. 400 for a
// value out of range, with nothing applied.
func (s *Server) handleSetArtifactSettings(w nethttp.ResponseWriter, r *nethttp.Request) {
	if s.ArtifactSettings == nil {
		nethttp.Error(w, "artifacts are not available on this daemon", nethttp.StatusServiceUnavailable)
		return
	}
	var req proto.ArtifactSettingsUpdate
	if err := decodeJSONBody(w, r, maxJSONBody, &req); err != nil {
		return
	}
	now, err := s.ArtifactSettings.Update(func(next artifacts.Settings) artifacts.Settings {
		if req.MaxPerChat != nil {
			next.MaxPerChat = *req.MaxPerChat
		}
		if req.MaxPerOrchestrator != nil {
			next.MaxPerOrchestrator = *req.MaxPerOrchestrator
		}
		return next
	})
	if err != nil {
		if errors.Is(err, artifacts.ErrInvalidSettings) {
			nethttp.Error(w, err.Error(), nethttp.StatusBadRequest)
			return
		}
		slog.Warn("artifacts: saving settings failed", "err", err)
		nethttp.Error(w, "the setting could not be saved", nethttp.StatusInternalServerError)
		return
	}
	writeJSON(w, artifactSettingsWire(now))
}

func artifactSettingsWire(st artifacts.Settings) proto.ArtifactSettings {
	return proto.ArtifactSettings{MaxPerChat: st.MaxPerChat, MaxPerOrchestrator: st.MaxPerOrchestrator}
}
