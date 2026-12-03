package pty

import (
	"context"
	"os"
	"time"

	"github.com/rudie-verweij/reck-connect/daemon/internal/sessions"
)

const (
	// DefaultHibernateAfter is no longer an idle limit: chats sleep by
	// memory, not by idle time (see memory_sleep.go). It remains the
	// "recently active" window the chat list uses for chats that never
	// sleep (Codex, or any chat while hibernation is off), and a non-zero
	// value marks hibernation as available.
	DefaultHibernateAfter = 75 * time.Minute
	// HibernateCheckInterval is how often memory is checked.
	HibernateCheckInterval = 5 * time.Second
)

// RunHibernator checks memory every interval and, while the hibernation
// setting is on, puts idle chats to sleep when free memory is below the
// floor or chats use more than the budget. It returns when ctx is done,
// or at once when hibernation is unavailable.
func (m *Manager) RunHibernator(ctx context.Context, interval time.Duration) {
	if m.hibernateAfter <= 0 {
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

// hibernateSweep is one periodic check of the memory rule. It returns
// how many panes it put to sleep. One pane failing never stops the pass.
func (m *Manager) hibernateSweep(_ time.Time) int {
	if m.hibernateWindow() <= 0 {
		return 0
	}
	return m.sleepForMemory(0, "memory check")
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
