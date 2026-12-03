package chats

import (
	"time"

	"github.com/rudie-verweij/reck-connect/daemon/internal/pty"
	"github.com/rudie-verweij/reck-connect/daemon/internal/sessions"
	"github.com/rudie-verweij/reck-connect/proto"
)

// ManagerSource adapts a *pty.Manager to Source.
type ManagerSource struct {
	M *pty.Manager
}

// NewManagerLister builds the Lister a daemon serves: live state from the
// manager, the awake rule from its hibernation setting.
func NewManagerLister(m *pty.Manager, machine string) *Lister {
	return &Lister{
		Src:     ManagerSource{M: m},
		Machine: machine,
		Now:     time.Now,
		Awake: func() (bool, time.Duration) {
			hs := m.HibernationSettings()
			within := time.Duration(hs.AfterSeconds) * time.Second
			if within <= 0 {
				within = DefaultAwakeWithin
			}
			return hs.Enabled, within
		},
	}
}

// Projects includes the hidden ones: the orchestrator's chats are chats.
func (s ManagerSource) Projects() []proto.Project {
	return append(s.M.Projects(), s.M.InternalProjects()...)
}

func (s ManagerSource) Panes(projectID string) []PaneView {
	detail, ok := s.M.ProjectDetail(projectID)
	if !ok {
		return nil
	}
	out := make([]PaneView, 0, len(detail.Panes))
	for _, info := range detail.Panes {
		pane, ok := s.M.PaneByID(info.ID)
		if !ok {
			continue
		}
		out = append(out, PaneView{
			ID:           info.ID,
			SessionID:    info.SessionID,
			Name:         paneLabel(info),
			Kind:         info.Kind,
			State:        info.State,
			AgentState:   pane.AgentState(),
			LastActivity: s.M.LastActivity(pane),
			ReportBack:   info.ReportBack,
			KeepAwake:    info.KeepAwake,
		})
	}
	return out
}

func paneLabel(p proto.Pane) string {
	switch {
	case p.DisplayName != "":
		return p.DisplayName
	case p.AutoName != "":
		return p.AutoName
	case p.SessionName != "":
		return p.SessionName
	}
	return string(p.Kind)
}

func (s ManagerSource) Sessions(projectID string) ([]sessions.Entry, error) {
	store := s.M.Sessions()
	if store == nil {
		return nil, nil
	}
	return store.List(projectID, sessions.ListOptions{})
}

func (s ManagerSource) SessionLabel(projectID string, e sessions.Entry) string {
	return s.M.SessionLabel(projectID, e)
}

func (s ManagerSource) TranscriptPath(projectID, sessionID string) (string, bool) {
	return s.M.TranscriptPath(projectID, sessionID)
}
