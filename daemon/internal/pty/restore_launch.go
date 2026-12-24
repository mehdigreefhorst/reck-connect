package pty

import (
	"log/slog"

	"github.com/rudie-verweij/reck-connect/daemon/internal/agent"
	"github.com/rudie-verweij/reck-connect/daemon/internal/sessions"
	"github.com/rudie-verweij/reck-connect/proto"
)

// Launch replay (issue #191).
//
// The satellite sends its launch extras — CLI flags such as --chrome,
// --effort, --enable-auto-mode, --remote-control, and the global "Reck
// Connect prompt" — on each create request. restore-orphans has no request
// to take them from, so restored panes came back without them.
//
// Rules:
//   - Every Claude/codex spawn records exactly the extras it ran with
//     (Entry.Launch), including none. The record always reflects the
//     latest launch, so flags a user removed in Settings and then resumed
//     without do not come back on the next reboot.
//   - Only restore-orphans replays a record: it brings back what was
//     running. A client-initiated spawn or resume uses what the client
//     sends (its current settings) and nothing else.
//   - A row recorded before Launch existed borrows the project's most
//     recent non-empty record of the same kind.

// launchFromOptions captures the extras a spawn ran with.
func launchFromOptions(opts CreatePaneOptions) *sessions.LaunchSpec {
	return &sessions.LaunchSpec{
		ExtraArgs:      append([]string(nil), opts.ExtraArgs...),
		GlobalPreamble: opts.GlobalPreamble,
		PinnedFlags:    append([]string(nil), opts.PinnedFlags...),
	}
}

// withLaunch returns opts carrying launch's extras. launch may be nil.
func withLaunch(opts CreatePaneOptions, launch *sessions.LaunchSpec) CreatePaneOptions {
	out := opts
	if launch == nil {
		return out
	}
	out.ExtraArgs = append([]string(nil), launch.ExtraArgs...)
	out.GlobalPreamble = launch.GlobalPreamble
	out.PinnedFlags = append([]string(nil), launch.PinnedFlags...)
	return out
}

// sessionModelFor returns the model and effort Claude session e last ran
// with, from its transcript; zero when unknown (issue #233). A model or
// effort chosen for the chat (LaunchSpec.Choice) goes over what the
// transcript said before the choice; anything it says after wins, so a
// /model the user runs in the chat keeps working as before.
func (m *Manager) sessionModelFor(e sessions.Entry) sessions.ModelSettings {
	dir := m.claudeProjectsDirOrDefault()
	s, _ := sessions.LastModelSettings(dir, e.Cwd, e.SessionID)
	if e.Launch == nil || e.Launch.Choice == nil {
		return s
	}
	c := *e.Launch.Choice
	after := sessions.ModelSettingsAfter(dir, e.Cwd, e.SessionID, c.At)
	switch {
	case c.Model == "":
	case !after.ModelDecided:
		s.Model, s.Exact = c.Model, true
	case after.Model != "":
		// A reply names the full id; keep the choice's variant (opus[1m]).
		s.Model, s.Exact = agent.ResumeModel(c.Model, true, after.Model), true
	}
	if c.Effort != "" && !after.EffortDecided {
		s.Effort = c.Effort
	}
	return s
}

// chosenArgs is extra with the chat's chosen model and effort, for a chat
// that starts fresh under its own id (it has no messages yet, so there is
// no session to take them from).
func chosenArgs(extra []string, e *sessions.Entry) []string {
	if e == nil || e.Launch == nil || e.Launch.Choice == nil {
		return extra
	}
	c := e.Launch.Choice
	return agent.ApplySessionModel(extra, sessions.ModelSettings{Model: c.Model, Effort: c.Effort, Exact: true}, nil)
}

// choiceOf is the model/effort chosen for e, nil when none.
func choiceOf(e *sessions.Entry) *sessions.ModelChoice {
	if e == nil || e.Launch == nil {
		return nil
	}
	return e.Launch.Clone().Choice
}

// recordedLaunchFor returns the extras restore-orphans should replay for
// row e: its own record, or for a legacy row the project's latest non-empty
// record of the same kind. nil when neither exists. Shell panes take no
// extras and always get nil.
func (m *Manager) recordedLaunchFor(projectID string, kind proto.PaneKind, e *sessions.Entry) *sessions.LaunchSpec {
	if kind == proto.PaneKindShell || m.sessions == nil {
		return nil
	}
	if e != nil && e.Launch != nil {
		return e.Launch.Clone()
	}
	latest, ok, err := m.sessions.LatestLaunch(projectID, kind)
	if err != nil {
		slog.Warn("sessions: latest launch lookup failed", "err", err, "project", projectID, "kind", kind)
		return nil
	}
	if !ok {
		return nil
	}
	latest.Choice = nil // another chat's
	return &latest
}

// hasLaunchExtras reports whether opts carries any replayable extras.
func hasLaunchExtras(opts CreatePaneOptions) bool {
	return len(opts.ExtraArgs) > 0 || opts.GlobalPreamble != ""
}
