package pty

import (
	"context"
	"log/slog"
	"os"
	"time"

	"github.com/rudie-verweij/reck-connect/daemon/internal/sessions"
	"github.com/rudie-verweij/reck-connect/proto"
)

const (
	// DefaultHibernateAfter is the idle time after which a Claude pane's
	// process is stopped. It is deliberately longer than the one-hour
	// prompt-cache lifetime Claude Code uses, so a pane that qualifies
	// has no warm cache left: hibernating it cannot cost cached tokens.
	DefaultHibernateAfter = 75 * time.Minute
	// HibernateCheckInterval is how often panes are checked.
	HibernateCheckInterval = 60 * time.Second
)

// RunHibernator checks every interval for Claude panes that have gone
// idle and hibernates them while the hibernation setting is on. It
// returns when ctx is done, or at once when the daemon was started with
// --hibernate-after=0.
func (m *Manager) RunHibernator(ctx context.Context, interval time.Duration) {
	if m.hibernateAfter <= 0 {
		// --hibernate-after=0: the setting can never turn it on.
		return
	}
	if interval <= 0 {
		interval = HibernateCheckInterval
	}
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-t.C:
			m.hibernateSweep(now)
		}
	}
}

// hibernateSweep makes one pass over all panes and hibernates those the
// idle policy selects. It returns how many it hibernated. One pane
// failing never stops the pass.
func (m *Manager) hibernateSweep(now time.Time) int {
	after := m.hibernateWindow()
	if after <= 0 {
		return 0
	}
	var (
		table    []byte
		tableErr error
		haveTbl  bool
	)
	hibernated := 0
	for _, pane := range m.AllPanes() {
		if pane.Kind != proto.PaneKindClaude {
			continue
		}
		pid, running := pane.Pid()
		if !running {
			continue
		}
		activity := m.lastActivity(pane)
		sig := IdleSignals{
			Kind:         pane.Kind,
			State:        pane.State(),
			AgentState:   pane.AgentState(),
			KeepAwake:    m.PaneKeepAwake(pane),
			LastActivity: activity,
		}
		// Everything but the child count is cheap; only list processes
		// once a pane has passed the other rules.
		if !ShouldHibernate(sig, now, after) {
			continue
		}
		if !haveTbl {
			table, tableErr = processTable()
			haveTbl = true
		}
		sig.ChildCount = -1
		if tableErr == nil {
			if n, err := countDescendants(table, pid); err == nil {
				sig.ChildCount = n
			}
		}
		if !ShouldHibernate(sig, now, after) {
			continue
		}
		if err := m.hibernatePaneIfQuietSince(pane.ID, activity); err != nil {
			slog.Warn("hibernate pane failed", "pane", pane.ID, "project", pane.ProjectID, "err", err)
			continue
		}
		slog.Info("hibernate pane",
			"pane", pane.ID,
			"project", pane.ProjectID,
			"idle_for", now.Sub(activity).Round(time.Second).String())
		hibernated++
	}
	return hibernated
}

// lastActivity is the latest moment a pane was demonstrably in use: its
// transcript was written (every model response does that), the user sent
// it input, or its process was started or woken.
func (m *Manager) lastActivity(p *Pane) time.Time {
	latest := p.StartedAt()
	if t := p.LastInputAt(); t.After(latest) {
		latest = t
	}
	if sid, _ := p.CurrentSession(); sid != "" {
		p.mu.Lock()
		cwd := p.Cwd
		p.mu.Unlock()
		if path, ok := sessions.FindTranscript(m.claudeProjectsDirOrDefault(), cwd, sid); ok {
			if st, err := os.Stat(path); err == nil && st.ModTime().After(latest) {
				latest = st.ModTime()
			}
		}
	}
	return latest
}

// LastActivity is the latest moment a pane was demonstrably in use. See
// lastActivity. Exported for the chat list, which orders and filters by it.
func (m *Manager) LastActivity(p *Pane) time.Time { return m.lastActivity(p) }

// TranscriptPath locates the transcript of a Claude session in a project,
// looking under the cwd the session ran in and then under the project
// root (a session may have run in a worktree below it).
func (m *Manager) TranscriptPath(projectID, sessionID string) (string, bool) {
	m.mu.RLock()
	p, ok := m.projects[projectID]
	m.mu.RUnlock()
	if !ok || sessionID == "" {
		return "", false
	}
	dir := m.claudeProjectsDirOrDefault()
	if dir == "" {
		return "", false
	}
	cwd := p.Cwd
	if m.sessions != nil {
		if e, found, err := m.sessions.Get(projectID, sessionID); err == nil && found {
			cwd = transcriptCwd(e, p.Cwd)
		}
	}
	if path, ok := sessions.FindTranscript(dir, cwd, sessionID); ok {
		return path, true
	}
	return sessions.FindTranscriptUnderProject(dir, p.Cwd, sessionID)
}
