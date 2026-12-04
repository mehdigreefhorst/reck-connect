package pty

import (
	"log/slog"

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
// with, from its transcript; zero when unknown (issue #233).
func (m *Manager) sessionModelFor(e sessions.Entry) sessions.ModelSettings {
	s, _ := sessions.LastModelSettings(m.claudeProjectsDirOrDefault(), e.Cwd, e.SessionID)
	return s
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
	return &latest
}

// hasLaunchExtras reports whether opts carries any replayable extras.
func hasLaunchExtras(opts CreatePaneOptions) bool {
	return len(opts.ExtraArgs) > 0 || opts.GlobalPreamble != ""
}
