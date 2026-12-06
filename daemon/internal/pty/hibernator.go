package pty

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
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
// transcript was written (every model response does that), or one of its
// subagents' (a background subagent writes only its own, under
// <session>/subagents/), the user sent it input, or its process was
// started or woken.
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
			if t := newestSubagentWrite(path); t.After(latest) {
				latest = t
			}
		}
	}
	return latest
}

// newestSubagentWrite is the latest write to a subagent transcript of the
// session whose transcript is path (<dir>/<session>.jsonl, subagents in
// <dir>/<session>/subagents/); zero when there are none.
//
// The dir's listing is cached by its mtime (a new subagent adds a file and
// changes it); every listed file is still stat'ed each time, since a
// running subagent appends to its own file, which leaves the dir alone,
// and that may be any of them, not only the newest.
func newestSubagentWrite(path string) time.Time {
	dir := filepath.Join(strings.TrimSuffix(path, ".jsonl"), "subagents")
	di, err := os.Stat(dir)
	if err != nil {
		return time.Time{}
	}
	names, ok := subagentListings.get(dir, di.ModTime())
	if !ok {
		subagentDirReads.Add(1)
		ents, err := os.ReadDir(dir)
		if err != nil {
			return time.Time{}
		}
		names = names[:0]
		for _, e := range ents {
			if !e.IsDir() && strings.HasSuffix(e.Name(), ".jsonl") {
				names = append(names, e.Name())
			}
		}
		subagentListings.put(dir, di.ModTime(), names)
	}
	var latest time.Time
	for _, n := range names {
		if fi, err := os.Stat(filepath.Join(dir, n)); err == nil && fi.ModTime().After(latest) {
			latest = fi.ModTime()
		}
	}
	return latest
}

// subagentDirReads counts listings read from disk (tests check the cache).
var subagentDirReads atomic.Int64

// subagentListings caches subagent dir listings by the dir's mtime.
var subagentListings = &dirListingCache{}

type dirListingCache struct {
	mu      sync.Mutex
	entries map[string]dirListing
}

type dirListing struct {
	mtime time.Time
	names []string
}

func (c *dirListingCache) get(dir string, mtime time.Time) ([]string, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	e, ok := c.entries[dir]
	if !ok || !e.mtime.Equal(mtime) {
		return nil, false
	}
	return e.names, true
}

func (c *dirListingCache) put(dir string, mtime time.Time, names []string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.entries == nil || len(c.entries) >= 1024 {
		c.entries = map[string]dirListing{}
	}
	c.entries[dir] = dirListing{mtime: mtime, names: append([]string(nil), names...)}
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
