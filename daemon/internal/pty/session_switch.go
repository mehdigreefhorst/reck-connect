package pty

import (
	"log/slog"
	"regexp"
	"time"

	"github.com/rudie-verweij/reck-connect/daemon/internal/sessions"
	"github.com/rudie-verweij/reck-connect/proto"
)

// In-pane session switches (issue #196).
//
// `/resume` or `/clear` inside a Claude pane moves that process to another
// session id; Claude Code announces it with a SessionStart hook. Unless the
// daemon follows, the pane stays registered under the id it was launched
// with — typically a transcript with no conversation — and the next restart
// restores that stub instead of the conversation the user was actually in.

var sessionUUIDRe = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

// CurrentSession returns the Claude session id and name the pane is running
// now. Unlike the launch-time values, these follow in-pane session switches.
// Empty for shell and codex panes.
func (p *Pane) CurrentSession() (id, name string) {
	p.sessMu.RLock()
	defer p.sessMu.RUnlock()
	return p.SessionID, p.SessionName
}

// setSession rebinds the pane to a Claude session, and tells the pane's
// holder (if it runs on one) so a reattach after a crash finds the session
// the pane is in now.
func (p *Pane) setSession(id, name string) {
	p.sessMu.Lock()
	p.SessionID = id
	p.SessionName = name
	p.sessMu.Unlock()
	p.pushHolderMeta()
}

// RecordClaudeSession rebinds a live Claude pane to sessionID after Claude
// Code reported switching to it. reportedCwd is the hook payload's cwd, used
// only for a session the index has never seen.
//
// The session's row becomes the pane's live row and inherits what belongs to
// the pane rather than to a conversation: the launch record, and the label
// the user gave the tab. The row the pane was launched under is retired so
// restore-orphans and the resume picker stop offering it under that label.
//
// Best-effort and conservative: a no-op for an invalid id, an unknown or
// non-Claude pane, an unchanged id, or a session another live pane already
// runs (two panes must never share a transcript).
func (m *Manager) RecordClaudeSession(paneID, sessionID, reportedCwd string) {
	if m.sessions == nil || paneID == "" || !sessionUUIDRe.MatchString(sessionID) {
		return
	}
	m.mu.Lock()
	pane, ok := m.byID[paneID]
	dup := ok && m.isSessionLiveLocked(sessionID)
	var projectRoot string
	if ok && pane != nil {
		projectRoot = m.projects[pane.ProjectID].Cwd
	}
	m.mu.Unlock()
	if !ok || pane == nil || pane.Kind != proto.PaneKindClaude {
		return
	}
	oldID, oldName := pane.CurrentSession()
	if oldID == "" || oldID == sessionID {
		return
	}
	projectID := pane.ProjectID
	if dup {
		slog.Warn("claude: pane reported a session another live pane runs — not rebinding",
			"pane", paneID, "project", projectID, "session", shortSessionID(sessionID))
		return
	}
	oldRow, _, err := m.sessions.Get(projectID, oldID)
	if err != nil {
		slog.Warn("sessions: lookup on session switch failed", "err", err, "project", projectID, "session", shortSessionID(oldID))
		return
	}
	target, known, err := m.sessions.Get(projectID, sessionID)
	if err != nil {
		slog.Warn("sessions: lookup on session switch failed", "err", err, "project", projectID, "session", shortSessionID(sessionID))
		return
	}
	now := time.Now().UTC()
	if !known {
		cwd := oldRow.Cwd
		if reportedCwd != "" && projectRoot != "" && isWithinProject(reportedCwd, projectRoot) {
			cwd = reportedCwd
		}
		target = sessions.Entry{
			Kind:      proto.PaneKindClaude,
			SessionID: sessionID,
			Name:      oldName,
			Cwd:       cwd,
			CreatedAt: now,
		}
	} else if target.Kind != proto.PaneKindClaude {
		return
	}
	target.LastActiveAt = now
	target.LastPaneID = pane.ID
	target.WasLive = true
	// The pane switching session is running.
	target.Awake = awakeTrue()
	target.Launch = oldRow.Launch.Clone()
	if target.Launch != nil && target.Launch.Choice != nil {
		// A new conversation goes on with what the chat runs now, which a
		// later /model may have changed. A known one keeps its own choice
		// (Upsert sees to that).
		// So does one started outside Reck, by what its transcript says.
		if _, ran := sessions.LastModelSettings(m.claudeProjectsDirOrDefault(), target.Cwd, sessionID); ran {
			target.Launch.Choice = nil
		} else {
			cur := m.sessionModelFor(oldRow)
			target.Launch.Choice = &sessions.ModelChoice{Model: cur.Model, Effort: cur.Effort, At: now}
		}
	}
	// Keep-awake is the user's setting for this pane, not for one
	// conversation: it follows the pane across /clear and /resume.
	target.KeepAwake = target.KeepAwake || oldRow.KeepAwake
	if oldRow.DisplayName != "" {
		// The tab's label follows the tab. Its auto-title baseline belonged
		// to the old transcript, so drop it; the next read re-captures it.
		target.DisplayName = oldRow.DisplayName
		target.AutoTitleAtRename = nil
	}
	if err := m.sessions.Upsert(projectID, target); err != nil {
		slog.Warn("sessions: upsert on session switch failed", "err", err, "project", projectID, "session", shortSessionID(sessionID))
		return
	}
	pane.setSession(sessionID, target.Name)
	if oldRow.DisplayName != "" {
		if err := m.sessions.SetDisplayName(projectID, oldID, ""); err != nil {
			slog.Warn("sessions: clearing label on switched-from session failed", "err", err, "project", projectID, "session", shortSessionID(oldID))
		}
	}
	if err := m.sessions.SetLive(projectID, oldID, false); err != nil {
		slog.Warn("sessions: retiring switched-from session failed", "err", err, "project", projectID, "session", shortSessionID(oldID))
	}
	m.NotifySessionSwitch(projectID, oldID, sessionID)
	slog.Info("claude: pane switched session",
		"pane", paneID, "project", projectID,
		"from", shortSessionID(oldID), "to", shortSessionID(sessionID), "known", known)
}
