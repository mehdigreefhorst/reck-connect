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
// Connect prompt" — only on the create request. A respawn that has no fresh
// request (restore-orphans after a reboot) or a partial one (the satellite's
// resume picker sends the prompt but not the flags) would otherwise come back
// without them. Fresh spawns record the extras on the session row; respawns
// fill in whatever the caller left out from that record.

// launchFromOptions captures the caller-supplied extras of a spawn.
func launchFromOptions(opts CreatePaneOptions) *sessions.LaunchSpec {
	return &sessions.LaunchSpec{
		ExtraArgs:      append([]string(nil), opts.ExtraArgs...),
		GlobalPreamble: opts.GlobalPreamble,
	}
}

// withRecordedLaunch returns opts with any extras the caller did not supply
// taken from recorded. Caller-supplied values win: a satellite that sends
// flags or a prompt is stating the current settings. recorded may be nil.
func withRecordedLaunch(opts CreatePaneOptions, recorded *sessions.LaunchSpec) CreatePaneOptions {
	if recorded == nil {
		return opts
	}
	out := opts
	if len(out.ExtraArgs) == 0 && len(recorded.ExtraArgs) > 0 {
		out.ExtraArgs = append([]string(nil), recorded.ExtraArgs...)
	}
	if out.GlobalPreamble == "" {
		out.GlobalPreamble = recorded.GlobalPreamble
	}
	return out
}

// recordedLaunchFor returns the launch extras to replay for row e: its own
// record, or — for a row written before records existed — the most recent
// record of the same kind in the project. nil when neither exists. Shell
// panes take no extras and always get nil.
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

// restoreMessagelessClaude handles an orphaned Claude row whose transcript
// holds no conversation (issue #192) — typically a pane that was named and
// never used. `claude --resume` cannot bring such a session back as a working
// pane, so it starts a fresh session with the same launch extras, carries the
// user's label over, and retires the empty row so later boots skip it.
func (m *Manager) restoreMessagelessClaude(projectID string, e sessions.Entry, cols, rows int) error {
	opts := withRecordedLaunch(CreatePaneOptions{}, m.recordedLaunchFor(projectID, proto.PaneKindClaude, &e))
	pane, err := m.CreatePaneWith(projectID, proto.PaneKindClaude, cols, rows, opts)
	if err != nil {
		return err
	}
	slog.Info("restore-orphans: session has no messages — started fresh instead of resuming",
		"project", projectID,
		"empty_session", shortSessionID(e.SessionID),
		"new_session", shortSessionID(pane.SessionID),
	)
	if e.DisplayName != "" && pane.SessionID != "" {
		if err := m.sessions.SetDisplayName(projectID, pane.SessionID, e.DisplayName); err != nil {
			slog.Warn("restore-orphans: carrying label to fresh session failed",
				"err", err, "project", projectID, "session", shortSessionID(pane.SessionID))
		}
	}
	if err := m.sessions.SetLive(projectID, e.SessionID, false); err != nil {
		slog.Warn("restore-orphans: retiring empty session failed",
			"err", err, "project", projectID, "session", shortSessionID(e.SessionID))
	}
	return nil
}

// firstNonNilEntry returns the first non-nil entry, or nil.
func firstNonNilEntry(entries ...*sessions.Entry) *sessions.Entry {
	for _, e := range entries {
		if e != nil {
			return e
		}
	}
	return nil
}
