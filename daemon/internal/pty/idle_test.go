package pty

import (
	"testing"
	"time"

	"github.com/rudie-verweij/reck-connect/proto"
)

func TestShouldHibernate(t *testing.T) {
	now := time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)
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
		name string
		mut  func(*IdleSignals)
		want bool
	}{
		{"quiet idle claude pane", func(*IdleSignals) {}, true},
		// No time rule: how long a chat has been quiet only orders the
		// candidates, it never disqualifies one.
		{"quiet for a minute", func(s *IdleSignals) { s.LastActivity = now.Add(-time.Minute) }, true},
		{"quiet for 10 hours", func(s *IdleSignals) { s.LastActivity = now.Add(-10 * time.Hour) }, true},
		{"agent state unknown", func(s *IdleSignals) { s.AgentState = proto.AgentStateUnknown }, true},
		{"working", func(s *IdleSignals) { s.AgentState = proto.AgentStateWorking }, false},
		{"needs attention", func(s *IdleSignals) { s.AgentState = proto.AgentStateAttention }, false},
		{"one child", func(s *IdleSignals) { s.ChildCount = 1 }, false},
		{"child count unknown", func(s *IdleSignals) { s.ChildCount = -1 }, false},
		{"keep awake", func(s *IdleSignals) { s.KeepAwake = true }, false},
		{"shell pane", func(s *IdleSignals) { s.Kind = proto.PaneKindShell }, false},
		{"codex pane", func(s *IdleSignals) { s.Kind = proto.PaneKindCodex }, false},
		{"already hibernated", func(s *IdleSignals) { s.State = proto.PaneStateHibernated }, false},
		{"exited", func(s *IdleSignals) { s.State = proto.PaneStateExited }, false},
		{"no activity recorded", func(s *IdleSignals) { s.LastActivity = time.Time{} }, false},
	}
	for _, c := range cases {
		sig := base()
		c.mut(&sig)
		if got := ShouldHibernate(sig); got != c.want {
			t.Errorf("%s: got %v, want %v", c.name, got, c.want)
		}
	}
}
