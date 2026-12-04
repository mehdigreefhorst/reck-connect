package pty

import (
	"slices"
	"strings"
	"testing"

	"github.com/rudie-verweij/reck-connect/proto"
)

func TestWithChatStart(t *testing.T) {
	base := CreatePaneOptions{Name: "x", ExtraArgs: []string{"--model", "fable", "--effort=low", "--verbose"}, PinnedFlags: []string{"--model", "--effort"}}
	got := withChatStart(base, &proto.ChatStart{Model: "opus", RemoteControl: "on"})
	if want := []string{"--effort=low", "--verbose", "--model", "opus", "--remote-control"}; !slices.Equal(got.ExtraArgs, want) {
		t.Errorf("args %v, want %v", got.ExtraArgs, want)
	}
	if !slices.Equal(got.PinnedFlags, []string{"--effort"}) {
		t.Errorf("a start model is not pinned (a /model in the chat survives a resume): %v", got.PinnedFlags)
	}
	if !slices.Equal(base.ExtraArgs, []string{"--model", "fable", "--effort=low", "--verbose"}) {
		t.Error("the input is not changed")
	}
	off := withChatStart(CreatePaneOptions{ExtraArgs: []string{"--remote-control", "--effort", "max"}}, &proto.ChatStart{RemoteControl: "off", Effort: "high"})
	if want := []string{"--effort", "high"}; !slices.Equal(off.ExtraArgs, want) {
		t.Errorf("off: %v", off.ExtraArgs)
	}
	if same := withChatStart(base, nil); !slices.Equal(same.ExtraArgs, base.ExtraArgs) {
		t.Error("nil start keeps the launch")
	}
}

func TestValidateChatStart(t *testing.T) {
	for _, ok := range []*proto.ChatStart{nil, {}, {Model: "opus", Effort: "high", RemoteControl: "on"}, {Model: "claude-opus-5-5[1m]"}} {
		if err := ValidateChatStart(ok); err != nil {
			t.Errorf("%+v: %v", ok, err)
		}
	}
	for _, bad := range []*proto.ChatStart{{Model: "opus --dangerously"}, {Model: "-x"}, {Effort: "huge"}, {RemoteControl: "yes"}} {
		if err := ValidateChatStart(bad); err == nil {
			t.Errorf("%+v accepted", bad)
		}
	}
}

// #243: a chat opened with a start configuration is launched with those
// flags, over the project's last launch, whatever Claude Code saved.
func TestOpenClaude_startsWithTheConfiguration(t *testing.T) {
	mgr, _, _ := newLaunchTestManager(t)
	p, err := mgr.OpenClaude("p1", "fix-login", &proto.ChatStart{Model: "opus", Effort: "high", RemoteControl: "on"})
	if err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(argvOf(t, p), " ")
	for _, want := range []string{"--model opus", "--effort high", "--remote-control"} {
		if !strings.Contains(joined, want) {
			t.Errorf("argv lacks %q: %s", want, joined)
		}
	}
	if _, err := mgr.OpenClaude("p1", "x", &proto.ChatStart{Model: "--evil"}); err == nil {
		t.Error("an invalid start is refused")
	}
}

func TestWithChatStart_remoteControlWithValueTurnedOff(t *testing.T) {
	got := withChatStart(CreatePaneOptions{ExtraArgs: []string{"--remote-control=x", "--chrome"}}, &proto.ChatStart{RemoteControl: "off"})
	if !slices.Equal(got.ExtraArgs, []string{"--chrome"}) {
		t.Errorf("%v", got.ExtraArgs)
	}
}
