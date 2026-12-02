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
	return out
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

// retireEmptySession moves the user's label from a message-less session to
// the fresh session that replaced it (issue #192) and takes the empty row out
// of auto-restore. The label is cleared on the old row so the resume picker
// doesn't offer two sessions under one name; the old transcript is left
// alone.
func (m *Manager) retireEmptySession(projectID string, empty sessions.Entry, freshSessionID string) {
	slog.Info("resume: session has no messages — started fresh instead",
		"project", projectID,
		"empty_session", shortSessionID(empty.SessionID),
		"new_session", shortSessionID(freshSessionID),
	)
	if empty.DisplayName != "" {
		if err := m.sessions.SetDisplayName(projectID, freshSessionID, empty.DisplayName); err != nil {
			slog.Warn("resume: carrying label to fresh session failed",
				"err", err, "project", projectID, "session", shortSessionID(freshSessionID))
		}
		if err := m.sessions.SetDisplayName(projectID, empty.SessionID, ""); err != nil {
			slog.Warn("resume: clearing label on empty session failed",
				"err", err, "project", projectID, "session", shortSessionID(empty.SessionID))
		}
	}
	if err := m.sessions.SetLive(projectID, empty.SessionID, false); err != nil {
		slog.Warn("resume: retiring empty session failed",
			"err", err, "project", projectID, "session", shortSessionID(empty.SessionID))
	}
}
