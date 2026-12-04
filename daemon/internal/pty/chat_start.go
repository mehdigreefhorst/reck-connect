package pty

import (
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/rudie-verweij/reck-connect/proto"
)

// withChatStart applies a chat's start configuration (#243) to the launch
// it would otherwise inherit from its project: the model and effort
// replace any there, and remote control is turned on or off. The start
// model is not pinned, so a /model the user runs in the chat survives a
// later resume. opts is not changed.
func withChatStart(opts CreatePaneOptions, start *proto.ChatStart) CreatePaneOptions {
	if start == nil {
		return opts
	}
	out := opts
	args := slices.Clone(opts.ExtraArgs)
	pinned := slices.Clone(opts.PinnedFlags)
	set := func(flag, value string) {
		if value == "" {
			return
		}
		args = append(dropValued(args, flag), flag, value)
		pinned = slices.DeleteFunc(pinned, func(f string) bool { return f == flag })
	}
	set("--model", start.Model)
	set("--effort", start.Effort)
	switch start.RemoteControl {
	case "on":
		if !slices.Contains(args, "--remote-control") {
			args = append(args, "--remote-control")
		}
	case "off":
		args = slices.DeleteFunc(args, func(a string) bool {
			return a == "--remote-control" || strings.HasPrefix(a, "--remote-control=")
		})
	}
	out.ExtraArgs, out.PinnedFlags = args, pinned
	return out
}

// dropValued removes a valued flag ("--model x" or "--model=x").
func dropValued(args []string, flag string) []string {
	out := make([]string, 0, len(args))
	for i := 0; i < len(args); i++ {
		switch {
		case args[i] == flag:
			i++ // and its value
		case strings.HasPrefix(args[i], flag+"="):
		default:
			out = append(out, args[i])
		}
	}
	return out
}

var (
	chatModelRe     = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:\[\]/-]{0,79}$`)
	chatEfforts     = []string{"", "low", "medium", "high", "xhigh", "max"}
	chatRemoteModes = []string{"", "on", "off"}
)

// ValidateChatStart refuses a start configuration that is not a model
// name, a known effort and on/off for remote control. nil is valid.
func ValidateChatStart(s *proto.ChatStart) error {
	if s == nil {
		return nil
	}
	if s.Model != "" && !chatModelRe.MatchString(s.Model) {
		return fmt.Errorf("%q is not a model name", s.Model)
	}
	if !slices.Contains(chatEfforts, s.Effort) {
		return fmt.Errorf("effort is low, medium, high, xhigh or max, not %q", s.Effort)
	}
	if !slices.Contains(chatRemoteModes, s.RemoteControl) {
		return errors.New(`remote_control is "on" or "off"`)
	}
	return nil
}
