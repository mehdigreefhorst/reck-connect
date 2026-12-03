package pty

import (
	"testing"
	"time"

	"github.com/rudie-verweij/reck-connect/proto"
)

func TestShouldHibernate(t *testing.T) {
	now := time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)
	const after = 75 * time.Minute
	base := func() IdleSignals {
		return IdleSignals{
			Kind:         proto.PaneKindClaude,
			State:        proto.PaneStateRunning,
			AgentState:   proto.AgentStateIdle,
			ChildCount:   0,
			LastActivity: now.Add(-76 * time.Minute),
		}
	}
	cases := []struct {
		name  string
		mut   func(*IdleSignals)
		after time.Duration
		want  bool
	}{
		{"quiet idle claude pane", func(*IdleSignals) {}, after, true},
		{"74 minutes quiet", func(s *IdleSignals) { s.LastActivity = now.Add(-74 * time.Minute) }, after, false},
		{"exactly 75 minutes", func(s *IdleSignals) { s.LastActivity = now.Add(-75 * time.Minute) }, after, true},
		{"agent state unknown", func(s *IdleSignals) { s.AgentState = proto.AgentStateUnknown }, after, true},
		{"working", func(s *IdleSignals) { s.AgentState = proto.AgentStateWorking }, after, false},
		{"needs attention", func(s *IdleSignals) { s.AgentState = proto.AgentStateAttention }, after, false},
		{"one child", func(s *IdleSignals) { s.ChildCount = 1 }, after, false},
		{"child count unknown", func(s *IdleSignals) { s.ChildCount = -1 }, after, false},
		{"keep awake", func(s *IdleSignals) { s.KeepAwake = true }, after, false},
		{"shell pane", func(s *IdleSignals) { s.Kind = proto.PaneKindShell }, after, false},
		{"codex pane", func(s *IdleSignals) { s.Kind = proto.PaneKindCodex }, after, false},
		{"already hibernated", func(s *IdleSignals) { s.State = proto.PaneStateHibernated }, after, false},
		{"exited", func(s *IdleSignals) { s.State = proto.PaneStateExited }, after, false},
		{"feature off", func(*IdleSignals) {}, 0, false},
		{"no activity recorded", func(s *IdleSignals) { s.LastActivity = time.Time{} }, after, false},
	}
	for _, c := range cases {
		sig := base()
		c.mut(&sig)
		if got := ShouldHibernate(sig, now, c.after); got != c.want {
			t.Errorf("%s: got %v, want %v", c.name, got, c.want)
		}
	}
}
