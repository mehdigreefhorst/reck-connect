package pty

import (
	"fmt"

	"github.com/rudie-verweij/reck-connect/daemon/internal/agent"
)

// ComposedPreamble is the system prompt a new Claude pane in projectID
// would be given with global as its global layer: what the claude
// adapter passes as --append-system-prompt. Callers check its size
// against agent.MaxPreambleBytes before saving what feeds it.
func (m *Manager) ComposedPreamble(projectID, global string) (string, error) {
	m.mu.Lock()
	proj, ok := m.projects[projectID]
	m.mu.Unlock()
	if !ok {
		return "", fmt.Errorf("project %q not found", projectID)
	}
	return m.ComposedPreambleWith(projectID, global, proj.Preamble)
}

// ComposedPreambleWith is ComposedPreamble with project in place of the
// project's own preamble, for checking one before it is saved.
func (m *Manager) ComposedPreambleWith(projectID, global, project string) (string, error) {
	m.mu.Lock()
	proj, ok := m.projects[projectID]
	m.mu.Unlock()
	if !ok {
		return "", fmt.Errorf("project %q not found", projectID)
	}
	return agent.ComposePreamble(m.buildPreambleCtx(proj), global, project), nil
}
