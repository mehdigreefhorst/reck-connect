package orchestrator

import (
	"testing"

	"github.com/rudie-verweij/reck-connect/proto"
)

func TestResolveChatStart(t *testing.T) {
	cases := []struct {
		name     string
		cfg      *proto.ChatStartSettings
		project  string
		override proto.ChatStart
		want     proto.ChatStart
	}{
		{"nothing set: Opus with remote control", nil, "p", proto.ChatStart{}, proto.ChatStart{Model: "opus", RemoteControl: "on"}},
		{"default replaced", &proto.ChatStartSettings{Default: proto.ChatStart{Model: "sonnet", Effort: "high"}}, "p", proto.ChatStart{}, proto.ChatStart{Model: "sonnet", Effort: "high"}},
		{"project over default, field by field",
			&proto.ChatStartSettings{Default: proto.ChatStart{Model: "opus", Effort: "high", RemoteControl: "on"}, Projects: map[string]proto.ChatStart{"p": {Effort: "low"}}},
			"p", proto.ChatStart{}, proto.ChatStart{Model: "opus", Effort: "low", RemoteControl: "on"}},
		{"other project keeps the default",
			&proto.ChatStartSettings{Default: proto.ChatStart{Model: "opus"}, Projects: map[string]proto.ChatStart{"p": {Model: "haiku"}}},
			"q", proto.ChatStart{}, proto.ChatStart{Model: "opus"}},
		{"call over project",
			&proto.ChatStartSettings{Default: proto.ChatStart{Model: "opus"}, Projects: map[string]proto.ChatStart{"p": {Model: "haiku", RemoteControl: "on"}}},
			"p", proto.ChatStart{Model: "fable", RemoteControl: "off"}, proto.ChatStart{Model: "fable", RemoteControl: "off"}},
	}
	for _, c := range cases {
		if got := ResolveChatStart(c.cfg, c.project, c.override); got != c.want {
			t.Errorf("%s: %+v, want %+v", c.name, got, c.want)
		}
	}
}

func TestSettings_ChatStartValidated(t *testing.T) {
	s := DefaultSettings()
	s.ChatStart = &proto.ChatStartSettings{Projects: map[string]proto.ChatStart{"p": {Effort: "huge"}}}
	if err := s.Validate(t.TempDir()); err == nil {
		t.Error("a bad project effort is accepted")
	}
	s.ChatStart = &proto.ChatStartSettings{Default: proto.ChatStart{Model: "x y"}}
	if err := s.Validate(t.TempDir()); err == nil {
		t.Error("a bad default model is accepted")
	}
	dir := t.TempDir()
	s.ChatStart = &proto.ChatStartSettings{Default: proto.ChatStart{Model: "opus"}, Projects: map[string]proto.ChatStart{"p": {Effort: "max"}}}
	if err := SaveSettings(dir, s); err != nil {
		t.Fatal(err)
	}
	got, err := LoadSettings(dir)
	if err != nil || got.ChatStart == nil || got.ChatStart.Projects["p"].Effort != "max" || got.ChatStart.Default.Model != "opus" {
		t.Errorf("round trip: %+v %v", got.ChatStart, err)
	}
}
