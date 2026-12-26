package chats

import (
	"encoding/json"
	"os"
	"strings"
	"time"

	"github.com/rudie-verweij/reck-connect/daemon/internal/events"
	"github.com/rudie-verweij/reck-connect/daemon/internal/pty"
	"github.com/rudie-verweij/reck-connect/daemon/internal/summaries"
	"github.com/rudie-verweij/reck-connect/proto"
)

// SummaryViews lists every open chat as the summaries scheduler sees it,
// the orchestrator's own (a hidden project, marked Hidden: summarised,
// never reported) included.
func SummaryViews(m *pty.Manager, machine string) []summaries.PaneView {
	var out []summaries.PaneView
	for _, proj := range summaryProjects(m) {
		detail, ok := m.ProjectDetail(proj.ID)
		if !ok {
			continue
		}
		for _, info := range detail.Panes {
			pane, ok := m.PaneByID(info.ID)
			if !ok {
				continue
			}
			out = append(out, summaryView(m, machine, proj, info, pane))
		}
	}
	return out
}

// SummaryViewFor is the scheduler's view of one pane, for its turn
// events; ok is false when the pane's project is unknown or hidden (the
// orchestrator's own turns are never reported).
func SummaryViewFor(m *pty.Manager, machine string, p *pty.Pane) (summaries.PaneView, bool) {
	if pty.IsHiddenProjectID(p.ProjectID) {
		return summaries.PaneView{}, false
	}
	for _, proj := range m.Projects() {
		if proj.ID != p.ProjectID {
			continue
		}
		detail, ok := m.ProjectDetail(proj.ID)
		if !ok {
			return summaries.PaneView{}, false
		}
		for _, info := range detail.Panes {
			if info.ID == p.ID {
				return summaryView(m, machine, proj, info, p), true
			}
		}
	}
	return summaries.PaneView{}, false
}

func summaryView(m *pty.Manager, machine string, proj proto.Project, info proto.Pane, pane *pty.Pane) summaries.PaneView {
	v := summaries.PaneView{
		ProjectID:   proj.ID,
		ProjectName: projectLabel(proj),
		ChatID:      MakeID(machine, proj.ID, info.ID, info.SessionID),
		ChatName:    paneLabel(info),
		SessionID:   info.SessionID,
		Cwd:         pane.CurrentCwd(),
		Hidden:      pty.IsHiddenProjectID(proj.ID),
		Claude:      info.Kind == proto.PaneKindClaude,
	}
	last := pane.LastTurn()
	v.Origin, v.OriginAt, v.Orchestrator = last.Origin, last.At, last.Orchestrator
	v.LastSubmitByUser = last.Origin == pty.OriginUser
	if v.Claude && info.SessionID != "" {
		if path, ok := m.TranscriptPath(proj.ID, info.SessionID); ok {
			v.TranscriptPath = path
			if st, err := os.Stat(path); err == nil {
				v.Activity.TranscriptMod = st.ModTime()
			}
		}
	}
	state := pane.AgentState()
	v.Activity.Working = state == proto.AgentStateWorking || state == proto.AgentStateAttention
	v.Activity.LastInput = pane.LastInputAt()
	v.Activity.LastOutput = pane.LastOutputAt()
	v.LastOrchestrator, v.LastOrchAt = pane.LastOrchestrator()
	if at, typing := pane.UnsubmittedInputAt(); typing {
		v.TypingAt = at
	}
	v.Asleep = pane.IsHibernated()
	v.Argv = pane.LaunchArgv()
	v.Env = pty.ForkEnv()
	return v
}

// needsYouDetail is the pending tool (name and a short input) or the
// question from a permission or elicitation hook payload.
func needsYouDetail(data json.RawMessage) string {
	var d struct {
		ToolName  string          `json:"tool_name"`
		ToolInput json.RawMessage `json:"tool_input"`
		Message   string          `json:"message"`
	}
	if len(data) == 0 || json.Unmarshal(data, &d) != nil {
		return ""
	}
	if d.ToolName != "" {
		in := strings.TrimSpace(string(d.ToolInput))
		var fields map[string]any
		if json.Unmarshal(d.ToolInput, &fields) == nil {
			for _, k := range []string{"command", "file_path", "url", "pattern", "description"} {
				if s, ok := fields[k].(string); ok && s != "" {
					in = s
					break
				}
			}
		}
		if in == "" || in == "null" || in == "{}" {
			return d.ToolName
		}
		return d.ToolName + ": " + truncateRunes(in, 200)
	}
	return truncateRunes(strings.TrimSpace(d.Message), 300)
}

// NewEventReporter returns the Manager.OnPaneEvent callback that feeds a
// chat's turn ends and needs-you moments to the summaries scheduler. It
// only records; forks run from the scheduler's tick.
func NewEventReporter(m *pty.Manager, sched *summaries.Scheduler, machine string) func(p *pty.Pane, e events.Event) {
	return func(p *pty.Pane, e events.Event) {
		if sched == nil {
			return
		}
		outcome, ok := OutcomeFor(e.Kind)
		if !ok {
			return
		}
		v, ok := SummaryViewFor(m, machine, p)
		if !ok {
			return
		}
		if outcome == "needs you" {
			// The turn waiting on the user is the one running, not the
			// latest typed (text typed meanwhile is queued behind it).
			running := p.CurrentTurn()
			v.Origin, v.OriginAt, v.Orchestrator = running.Origin, running.At, running.Orchestrator
			sched.NeedsYou(v, needsYouDetail(e.Data))
			return
		}
		// A Stop ends the oldest open turn; a prompt typed during it runs
		// next.
		ended, next := p.FinishTurn()
		v.Origin, v.OriginAt, v.Orchestrator, v.NextStarted = ended.Origin, ended.At, ended.Orchestrator, next
		v.EndedAt = time.Now()
		sched.TurnEnded(v, outcome)
	}
}

// ResumeArgvFor is the scheduler's ResumeArgv: the command waking the
// chat would run (pty.Manager.ResumeArgv).
func ResumeArgvFor(m *pty.Manager) func(projectID, sessionID string) ([]string, string, error) {
	return m.ResumeArgv
}

// ClosedSummaryView is the scheduler's Closed: the view of a Claude chat
// that has only its session row. Its command is built at fork time.
func ClosedSummaryView(m *pty.Manager, machine string) func(projectID, sessionID string) (summaries.PaneView, bool) {
	return func(projectID, sessionID string) (summaries.PaneView, bool) {
		store := m.Sessions()
		if store == nil || sessionID == "" {
			return summaries.PaneView{}, false
		}
		e, found, err := store.Get(projectID, sessionID)
		if err != nil || !found || (e.Kind != "" && e.Kind != proto.PaneKindClaude) {
			return summaries.PaneView{}, false
		}
		var proj proto.Project
		for _, p := range summaryProjects(m) {
			if p.ID == projectID {
				proj = p
			}
		}
		if proj.ID == "" {
			return summaries.PaneView{}, false
		}
		v := summaries.PaneView{
			ProjectID:   projectID,
			ProjectName: projectLabel(proj),
			ChatID:      MakeID(machine, projectID, "", sessionID),
			ChatName:    e.Name,
			SessionID:   sessionID,
			Cwd:         e.Cwd,
			Claude:      true,
			Hidden:      pty.IsHiddenProjectID(projectID),
			Env:         pty.ForkEnv(),
		}
		if path, ok := m.TranscriptPath(projectID, sessionID); ok {
			v.TranscriptPath = path
			if st, err := os.Stat(path); err == nil {
				v.Activity.TranscriptMod = st.ModTime()
			}
		}
		return v, true
	}
}

// summaryProjects are the listed projects plus the hidden ones (the
// orchestrator's), whose chats are summarised too.
func summaryProjects(m *pty.Manager) []proto.Project {
	out := m.Projects()
	for _, id := range m.HiddenProjectIDs() {
		if d, ok := m.ProjectDetail(id); ok {
			out = append(out, proto.Project{ID: id, Name: d.Name, Cwd: d.Cwd})
		}
	}
	return out
}
